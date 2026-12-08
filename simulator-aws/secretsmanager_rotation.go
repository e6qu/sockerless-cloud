package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
	"github.com/e6qu/sockerless-cloud/sim/secretver"
)

// A Lambda rotation stages an empty AWSPENDING version under the rotation's
// token and invokes the rotation function once per step with Step, SecretId,
// ClientRequestToken and RotationToken (secretsmanager-rotation-lambda.md.gz).
// The function fills the pending version in createSecret and moves AWSCURRENT
// to it in finishSecret (secretsmanager-rotation-lambda-functions.md.gz).
var smRotationSteps = []string{"createSecret", "setSecret", "testSecret", "finishSecret"}

// SMRotation is a rotation in flight: the steps it invokes and how many have
// succeeded, so a restarted simulator resumes it at the next step.
type SMRotation struct {
	Token         string   `json:"Token"`
	RotationToken string   `json:"RotationToken"`
	FunctionARN   string   `json:"FunctionARN"`
	Steps         []string `json:"Steps"`
	Done          int      `json:"Done,omitempty"`
}

// The service principal a rotation function's resource policy admits.
const smServicePrincipal = "secretsmanager.amazonaws.com"

var smRotations *deadline.Queue

func registerSecretsManagerRotations(srv *sim.Server) {
	smRotations = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "sm_secret_rotations"), smSettleScheduledRotation)
}

// recoverSecretsManagerRotations arms the rotation schedule and resumes the
// rotations a stopped simulator left in flight. It runs once every slice is
// registered, because a rotation invokes AWS Lambda.
func recoverSecretsManagerRotations() {
	for _, row := range smSecrets.ListPrefix("") {
		if row.Item.Rotation != nil {
			key := row.ID
			bg.Go(func() { smRunRotation(key) })
		}
	}
	smRotations.Start()
}

// smSettleScheduledRotation starts the rotation the secret's schedule names.
func smSettleScheduledRotation(key string, _ time.Time) {
	secret, ok := smSecrets.Get(key)
	if !ok || secret.DeletedDate != 0 || !secret.RotationEnabled || secret.RotationLambdaARN == "" {
		return
	}
	if _, refusal := smBeginRotation(key, sim.NewUUID(), secret.RotationLambdaARN, smRotationSteps); refusal != "" {
		fmt.Fprintf(os.Stderr, "[sim-secretsmanager] scheduled rotation of %s: %s\n", secret.ARN, refusal)
		smScheduleNextRotation(key)
		return
	}
	smRecordRotationEvent(secret, smRotationSteps, "Started")
	bg.Go(func() { smRunRotation(key) })
}

// smRecordRotationEvent records the AWS Service Event the rotation's outcome
// names in secretsmanager-cloudtrail-log-entries.md.gz: RotationStarted,
// RotationSucceeded or RotationFailed, or their TestRotation forms for a
// rotation that only tests the function.
func smRecordRotationEvent(secret SMSecret, steps []string, outcome string) {
	name := "Rotation" + outcome
	if !slices.Equal(steps, smRotationSteps) {
		name = "Test" + name
	}
	cloudTrailRecord(CloudTrailEvent{
		EventName: name, EventSource: smServicePrincipal, InvokedBy: smServicePrincipal, EventType: "AwsServiceEvent",
		Resources: []CloudTrailResource{{ResourceType: "AWS::SecretsManager::Secret", ResourceName: secret.Name}},
	})
}

// smPreviousRotationMessage refuses a rotation while AWSPENDING names a version
// other than AWSCURRENT's, which the RotateSecret reference treats as a
// rotation still in progress.
const smPreviousRotationMessage = "A previous rotation isn't complete. That rotation will be reattempted."

// smBeginRotation stages an empty AWSPENDING version under token and records
// the rotation, or returns why the secret cannot start one.
func smBeginRotation(key, token, functionARN string, steps []string) (SMSecret, string) {
	var refusal string
	smUpdate(key, func(s *SMSecret) {
		pending, current := secretver.Holder(s.Versions, "AWSPENDING"), secretver.Holder(s.Versions, "AWSCURRENT")
		if s.Rotation != nil || (pending >= 0 && pending != current) {
			refusal = smPreviousRotationMessage
			return
		}
		if secretver.Find(s.Versions, token) >= 0 {
			refusal = smVersionExistsMessage
			return
		}
		s.Versions = append(s.Versions, SMSecretVersion{VersionId: token, CreatedDate: float64(time.Now().UnixMilli()) / 1e3})
		secretver.Attach(s.Versions, "AWSPENDING", token)
		s.Rotation = &SMRotation{Token: token, RotationToken: sim.NewUUID(), FunctionARN: functionARN, Steps: steps}
	})
	secret, _ := smSecrets.Get(key)
	return secret, refusal
}

// errSMRotationInvoke is a step Secrets Manager could not invoke at all, as
// opposed to one the function ran and failed.
var errSMRotationInvoke = errors.New("secrets manager cannot invoke the rotation function")

// smInvokeRotationStep invokes the function for one step as Secrets Manager's
// service principal and waits for its answer.
func smInvokeRotationStep(ctx context.Context, secret SMSecret, rotation SMRotation, step string) error {
	payload, _ := json.Marshal(map[string]string{
		"Step":               step,
		"SecretId":           secret.ARN,
		"ClientRequestToken": rotation.Token,
		"RotationToken":      rotation.RotationToken,
	})
	header := http.Header{"X-Amz-Invocation-Type": {"RequestResponse"}, "Content-Type": {"application/json"}}
	response, err := awsCallResponse(ctx, awsActor{Service: smServicePrincipal, Source: secret.ARN}, "lambda",
		http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(rotation.FunctionARN)+"/invocations", header, payload)
	if err != nil {
		return fmt.Errorf("%w: %v", errSMRotationInvoke, err)
	}
	if response.StatusCode >= 400 {
		code, message := awsJSONError(response.Header(), response.Body.Bytes())
		return fmt.Errorf("%w: %s: %s", errSMRotationInvoke, code, message)
	}
	if kind := response.Header().Get("X-Amz-Function-Error"); kind != "" {
		return fmt.Errorf("error when executing lambda %s during %s step: %s: %s", rotation.FunctionARN, step, kind, response.Body.String())
	}
	return nil
}

// smRunRotation invokes the rotation's remaining steps in order and settles
// the rotation: a test-only rotation removes the version it staged, a
// successful one records the rotation date, and a failed one leaves the
// AWSPENDING version for the next rotation to find.
func smRunRotation(key string) {
	ctx := context.Background()
	for {
		secret, ok := smSecrets.Get(key)
		if !ok || secret.Rotation == nil {
			return
		}
		rotation := *secret.Rotation
		if rotation.Done == len(rotation.Steps) {
			smFinishRotation(key, nil)
			return
		}
		if err := smInvokeRotationStep(ctx, secret, rotation, rotation.Steps[rotation.Done]); err != nil {
			smFinishRotation(key, err)
			return
		}
		smUpdate(key, func(s *SMSecret) {
			if s.Rotation != nil && s.Rotation.Token == rotation.Token {
				s.Rotation.Done++
			}
		})
	}
}

func smFinishRotation(key string, failure error) {
	var finished *SMRotation
	smUpdate(key, func(s *SMSecret) {
		rotation := s.Rotation
		if rotation == nil {
			return
		}
		finished = rotation
		s.Rotation = nil
		if !slices.Equal(rotation.Steps, smRotationSteps) {
			if i := secretver.Find(s.Versions, rotation.Token); i >= 0 && s.Versions[i].SecretString == "" && len(s.Versions[i].SecretBinary) == 0 {
				s.Versions = slices.Delete(s.Versions, i, i+1)
			} else {
				secretver.Detach(s.Versions, "AWSPENDING", rotation.Token)
			}
			return
		}
		if failure == nil {
			s.LastRotatedDate = float64(time.Now().Unix())
		}
	})
	secret, _ := smSecrets.Get(key)
	if finished != nil {
		outcome := "Succeeded"
		if failure != nil {
			outcome = "Failed"
		}
		smRecordRotationEvent(secret, finished.Steps, outcome)
	}
	if failure != nil {
		fmt.Fprintf(os.Stderr, "[sim-secretsmanager] rotation of %s failed: %v\n", secret.ARN, failure)
	}
	smScheduleNextRotation(key)
}

// smScheduleNextRotation sets NextRotationDate from the rotation rules and
// arms the schedule, counted from the last rotation: the end of the next
// rotation window, the latest the rotation occurs, when a ScheduleExpression
// opens windows, else AutomaticallyAfterDays after the last rotation.
func smScheduleNextRotation(key string) {
	var next time.Time
	smUpdate(key, func(s *SMSecret) {
		s.NextRotationDate = 0
		if !s.RotationEnabled {
			return
		}
		from := time.Now()
		if s.LastRotatedDate != 0 {
			from = time.Unix(int64(s.LastRotatedDate), 0)
		}
		if schedule, _ := smParseRotationRules(s.RotationRules); schedule != nil {
			start, end, ok := schedule.next(from)
			if ok {
				next = start
				s.NextRotationDate = float64(end.Unix())
			}
			return
		}
		if s.RotationRules.AutomaticallyAfterDays <= 0 {
			return
		}
		next = from.Add(time.Duration(s.RotationRules.AutomaticallyAfterDays) * 24 * time.Hour)
		s.NextRotationDate = float64(next.Unix())
	})
	if next.IsZero() {
		smRotations.Cancel(key)
		return
	}
	smRotations.Schedule(key, next)
}
