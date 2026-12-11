package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// ecs-idempotency.md.gz holds a client token per cluster. A RunTask token
// lives 24 hours, or until an hour after its last task stopped if that comes
// first; RunTask refuses other parameters with ConflictException.
const (
	ecsRunTaskTokenWindow      = 24 * time.Hour
	ecsRunTaskTokenAfterStop   = time.Hour
	ecsRunTaskTokenLimit       = 64
	ecsCreateServiceTokenLimit = 36
)

// ECSRunTaskToken is what a RunTask under a client token launched.
type ECSRunTaskToken struct {
	TaskArns []string     `json:"taskArns"`
	Failures []ecsFailure `json:"failures"`
}

var ecsRunTaskTokens *idem.Ledger[ECSRunTaskToken]

const ecsTarget = "AmazonEC2ContainerServiceV20141113."

func registerECSClientTokens(r *AWSRouter, srv *sim.Server) {
	ecsRunTaskTokens = idem.New[ECSRunTaskToken](srv.DB(), "ecs_run_task_tokens", ecsRunTaskTokenWindow)
	ecsRunTaskTokens.LapseWhen(ecsRunTaskTokenLapsed)
	r.Wrap(ecsTarget+"RunTask", ecsRunTaskWithClientToken)

	creates := idem.New[AWSClientTokenAnswer](srv.DB(), "ecs_client_tokens", 0)
	for operation, clusterMember := range map[string]string{
		"CreateService": "cluster", "CreateTaskSet": "cluster", "CreateDaemon": "clusterArn",
	} {
		r.Wrap(ecsTarget+operation, awsJSONClientToken{
			ledger:  creates,
			member:  "clientToken",
			invalid: awsTokenOfPrintableASCII(ecsCreateServiceTokenLimit),
			scope: func(params map[string]any) string {
				cluster, _ := params[clusterMember].(string)
				return operation + "\x00" + ecsClusterNameFromRef(cluster)
			},
			refuse: func(w http.ResponseWriter, problem string) {
				AWSError(w, "InvalidParameterException", problem, http.StatusBadRequest)
			},
		}.wrap)
	}
	// The model says CreateGateway ignores a request whose token matches a
	// previous one, without an error.
	r.Wrap(ecsTarget+"CreateGateway", awsJSONClientToken{
		ledger:         creates,
		member:         "clientToken",
		scope:          func(map[string]any) string { return "CreateGateway" },
		ignoreMismatch: true,
		refuse: func(w http.ResponseWriter, problem string) {
			AWSError(w, "InvalidParameterException", problem, http.StatusBadRequest)
		},
	}.wrap)
}

// ecsRunTaskTokenLapsed reports whether every task a token launched stopped
// more than an hour ago.
func ecsRunTaskTokenLapsed(launched ECSRunTaskToken, now time.Time) bool {
	if len(launched.TaskArns) == 0 {
		return false
	}
	var lastStop time.Time
	for _, arn := range launched.TaskArns {
		task, ok := ecsTasks.Get(ECSTask{TaskArn: arn}.TaskID())
		if !ok {
			continue
		}
		if task.LastStatus != ECSTaskStatusStopped || task.StoppedAt == nil {
			return false
		}
		if stopped := ecsEpochTime(*task.StoppedAt); stopped.After(lastStop) {
			lastStop = stopped
		}
	}
	return now.Sub(lastStop) >= ecsRunTaskTokenAfterStop
}

var errECSRunTaskNotRecorded = errors.New("the request failed")

func ecsRunTaskWithClientToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			AWSError(w, "SerializationException", "read request: "+err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var params map[string]any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&params) != nil {
			next(w, r)
			return
		}
		token, _ := params["clientToken"].(string)
		if token == "" {
			next(w, r)
			return
		}
		if problem := awsTokenOfPrintableASCII(ecsRunTaskTokenLimit)(token); problem != "" {
			AWSError(w, "InvalidParameterException", problem, http.StatusBadRequest)
			return
		}
		delete(params, "clientToken")
		cluster, _ := params["cluster"].(string)
		launched, replayed, err := ecsRunTaskTokens.Do(ecsClusterNameFromRef(cluster), token, params, func() (ECSRunTaskToken, error) {
			capture := &awsCapturingWriter{ResponseWriter: w}
			next(capture, r)
			if capture.status < 200 || capture.status > 299 {
				return ECSRunTaskToken{}, errECSRunTaskNotRecorded
			}
			var answer struct {
				Tasks []struct {
					TaskArn string `json:"taskArn"`
				} `json:"tasks"`
				Failures []ecsFailure `json:"failures"`
			}
			if err := json.Unmarshal(capture.body.Bytes(), &answer); err != nil {
				return ECSRunTaskToken{}, err
			}
			launched := ECSRunTaskToken{Failures: answer.Failures}
			for _, task := range answer.Tasks {
				launched.TaskArns = append(launched.TaskArns, task.TaskArn)
			}
			return launched, nil
		})
		switch {
		case errors.Is(err, idem.ErrMismatch):
			body := map[string]any{"resourceIds": launched.TaskArns}
			for key, value := range awsJSONErrorBody(w, "ecs", "ConflictException",
				"The client token "+token+" was already used with different parameters.") {
				body[key] = value
			}
			awsWriteJSONErrorBody(w, awsJSON11, http.StatusBadRequest, "ConflictException", body)
		case err != nil || !replayed:
		default:
			sim.WriteJSON(w, http.StatusOK, map[string]any{
				"tasks":    ecsRunTaskReplayTasks(launched.TaskArns),
				"failures": launched.Failures,
			})
		}
	}
}

// ecsRunTaskReplayTasks answers a retry with each task as it stands; a task
// that has stopped carries only its ARN, last status and desired status.
func ecsRunTaskReplayTasks(arns []string) []any {
	tasks := make([]any, 0, len(arns))
	for _, arn := range arns {
		task, ok := ecsTasks.Get(ECSTask{TaskArn: arn}.TaskID())
		switch {
		case !ok:
			tasks = append(tasks, map[string]any{
				"taskArn": arn, "lastStatus": ECSTaskStatusStopped, "desiredStatus": ECSTaskStatusStopped,
			})
		case task.LastStatus == ECSTaskStatusStopped:
			tasks = append(tasks, map[string]any{
				"taskArn": arn, "lastStatus": task.LastStatus, "desiredStatus": task.DesiredStatus,
			})
		default:
			tasks = append(tasks, ecsTaskWire{ECSTask: task, includeTags: true})
		}
	}
	return tasks
}
