package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"cloud.google.com/go/cloudtasks/apiv2/cloudtaskspb"
	iampb "cloud.google.com/go/iam/apiv1/iampb"
	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

// google.cloud.tasks.v2.CloudTasks on the shared gRPC server, for the Go
// client's default cloudtasks.NewClient. It runs the REST slice's queue and
// task functions: the REST resources are the protos' JSON mapping, so each
// message crosses through protojson.

type cloudTasksGRPC struct {
	cloudtaskspb.UnimplementedCloudTasksServer
}

func registerCloudTasksGRPC(gs *grpc.Server) {
	cloudtaskspb.RegisterCloudTasksServer(gs, &cloudTasksGRPC{})
}

var cloudTasksIAM = grpcResourceIAM{
	exists: func(name string) bool {
		_, ok := ctQueues.Get(name)
		return ok
	},
	notFound: func(name string) error { return ctMissing("Queue", name).grpc() },
}

// ctFromProto reads a proto message into the REST slice's JSON shape.
func ctFromProto(m proto.Message, out any) error {
	raw, err := protojson.Marshal(m)
	if err != nil {
		return status.Errorf(codes.Internal, "render %T: %v", m, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return status.Errorf(codes.InvalidArgument, "%v", err)
	}
	return nil
}

// ctToProto renders a REST resource as the proto message it maps.
func ctToProto[P proto.Message](v any, out P) (P, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return out, status.Errorf(codes.Internal, "render %T: %v", v, err)
	}
	if err := protojson.Unmarshal(raw, out); err != nil {
		return out, status.Errorf(codes.Internal, "render %T: %v", out, err)
	}
	return out, nil
}

func ctQueueProto(q CTQueue, refused *ctError) (*cloudtaskspb.Queue, error) {
	if refused != nil {
		return nil, refused.grpc()
	}
	return ctToProto(q, &cloudtaskspb.Queue{})
}

func ctTaskProto(task CTTask, refused *ctError) (*cloudtaskspb.Task, error) {
	if refused != nil {
		return nil, refused.grpc()
	}
	return ctToProto(task, &cloudtaskspb.Task{})
}

func ctViewOf(view cloudtaskspb.Task_View) protoEnum[ctTaskView] {
	if view == cloudtaskspb.Task_VIEW_UNSPECIFIED {
		return ""
	}
	return protoEnum[ctTaskView](view.String())
}

// ctQueueOfTask is the queue a task name projects/P/locations/L/queues/Q/tasks/T
// lies in, and the task's id.
func ctQueueOfTask(name string) (queue, id string) {
	i := strings.LastIndex(name, "/tasks/")
	if i < 0 {
		return name, ""
	}
	return name[:i], name[i+len("/tasks/"):]
}

func (s *cloudTasksGRPC) ListQueues(_ context.Context, req *cloudtaskspb.ListQueuesRequest) (*cloudtaskspb.ListQueuesResponse, error) {
	queues, refused := ctListQueues(req.GetParent(), req.GetFilter())
	if refused != nil {
		return nil, refused.grpc()
	}
	page, next, err := grpcKeyPage(queues, req.GetPageSize(), req.GetPageToken(), ctByName[CTQueue]())
	if err != nil {
		return nil, err
	}
	out := &cloudtaskspb.ListQueuesResponse{NextPageToken: next}
	for _, q := range page {
		m, err := ctToProto(q, &cloudtaskspb.Queue{})
		if err != nil {
			return nil, err
		}
		out.Queues = append(out.Queues, m)
	}
	return out, nil
}

func (s *cloudTasksGRPC) GetQueue(_ context.Context, req *cloudtaskspb.GetQueueRequest) (*cloudtaskspb.Queue, error) {
	return ctQueueProto(ctGetQueue(req.GetName()))
}

func (s *cloudTasksGRPC) CreateQueue(_ context.Context, req *cloudtaskspb.CreateQueueRequest) (*cloudtaskspb.Queue, error) {
	var q CTQueue
	if err := ctFromProto(req.GetQueue(), &q); err != nil {
		return nil, err
	}
	return ctQueueProto(ctCreateQueue(req.GetParent(), q))
}

func (s *cloudTasksGRPC) UpdateQueue(_ context.Context, req *cloudtaskspb.UpdateQueueRequest) (*cloudtaskspb.Queue, error) {
	var patch CTQueue
	if err := ctFromProto(req.GetQueue(), &patch); err != nil {
		return nil, err
	}
	return ctQueueProto(ctUpdateQueue(req.GetQueue().GetName(), patch, strings.Join(req.GetUpdateMask().GetPaths(), ",")))
}

func (s *cloudTasksGRPC) DeleteQueue(_ context.Context, req *cloudtaskspb.DeleteQueueRequest) (*emptypb.Empty, error) {
	if refused := ctDeleteQueue(req.GetName()); refused != nil {
		return nil, refused.grpc()
	}
	return &emptypb.Empty{}, nil
}

func (s *cloudTasksGRPC) PurgeQueue(_ context.Context, req *cloudtaskspb.PurgeQueueRequest) (*cloudtaskspb.Queue, error) {
	return ctQueueProto(ctChangeQueue(req.GetName(), "purge", time.Now().UTC()))
}

func (s *cloudTasksGRPC) PauseQueue(_ context.Context, req *cloudtaskspb.PauseQueueRequest) (*cloudtaskspb.Queue, error) {
	return ctQueueProto(ctChangeQueue(req.GetName(), "pause", time.Now().UTC()))
}

func (s *cloudTasksGRPC) ResumeQueue(_ context.Context, req *cloudtaskspb.ResumeQueueRequest) (*cloudtaskspb.Queue, error) {
	return ctQueueProto(ctChangeQueue(req.GetName(), "resume", time.Now().UTC()))
}

func (s *cloudTasksGRPC) GetIamPolicy(_ context.Context, req *iampb.GetIamPolicyRequest) (*iampb.Policy, error) {
	return cloudTasksIAM.get(req)
}

func (s *cloudTasksGRPC) SetIamPolicy(_ context.Context, req *iampb.SetIamPolicyRequest) (*iampb.Policy, error) {
	return cloudTasksIAM.set(req)
}

// TestIamPermissions answers for a queue whether or not it exists, as the
// REST method does.
func (s *cloudTasksGRPC) TestIamPermissions(ctx context.Context, req *iampb.TestIamPermissionsRequest) (*iampb.TestIamPermissionsResponse, error) {
	return cloudTasksIAM.test(ctx, req), nil
}

func (s *cloudTasksGRPC) ListTasks(_ context.Context, req *cloudtaskspb.ListTasksRequest) (*cloudtaskspb.ListTasksResponse, error) {
	tasks, refused := ctListTasks(req.GetParent(), ctViewOf(req.GetResponseView()))
	if refused != nil {
		return nil, refused.grpc()
	}
	page, next, err := grpcKeyPage(tasks, req.GetPageSize(), req.GetPageToken(), ctByName[CTTask]())
	if err != nil {
		return nil, err
	}
	out := &cloudtaskspb.ListTasksResponse{NextPageToken: next}
	for _, task := range page {
		m, err := ctToProto(task, &cloudtaskspb.Task{})
		if err != nil {
			return nil, err
		}
		out.Tasks = append(out.Tasks, m)
	}
	return out, nil
}

func (s *cloudTasksGRPC) GetTask(_ context.Context, req *cloudtaskspb.GetTaskRequest) (*cloudtaskspb.Task, error) {
	task, refused := ctGetTask(ctQueueOfTask(req.GetName()))
	return ctTaskProto(ctView(task, ctViewOf(req.GetResponseView())), refused)
}

func (s *cloudTasksGRPC) CreateTask(_ context.Context, req *cloudtaskspb.CreateTaskRequest) (*cloudtaskspb.Task, error) {
	var task CTTask
	if err := ctFromProto(req.GetTask(), &task); err != nil {
		return nil, err
	}
	created, refused := ctCreateTask(req.GetParent(), task, time.Now().UTC())
	if refused == nil {
		ctRun.kick(req.GetParent())
	}
	return ctTaskProto(ctView(created, ctViewOf(req.GetResponseView())), refused)
}

func (s *cloudTasksGRPC) DeleteTask(_ context.Context, req *cloudtaskspb.DeleteTaskRequest) (*emptypb.Empty, error) {
	queue, id := ctQueueOfTask(req.GetName())
	if refused := ctDeleteTask(queue, id, time.Now().UTC()); refused != nil {
		return nil, refused.grpc()
	}
	return &emptypb.Empty{}, nil
}

func (s *cloudTasksGRPC) RunTask(_ context.Context, req *cloudtaskspb.RunTaskRequest) (*cloudtaskspb.Task, error) {
	queue, id := ctQueueOfTask(req.GetName())
	task, ok := ctRunTask(queue, id)
	if !ok {
		return nil, ctMissing("Task", req.GetName()).grpc()
	}
	return ctTaskProto(ctView(task, ctViewOf(req.GetResponseView())), nil)
}

func (s *cloudTasksGRPC) BatchCreateTasks(_ context.Context, req *cloudtaskspb.BatchCreateTasksRequest) (*longrunningpb.Operation, error) {
	requests := make([]ctTaskRequest, len(req.GetRequests()))
	for i, each := range req.GetRequests() {
		if err := ctFromProto(each, &requests[i]); err != nil {
			return nil, err
		}
	}
	run, refused := ctBatchCreate(req.GetParent(), requests)
	return ctBatchProto(req.GetParent(), req.GetRequestId(), run, refused)
}

func (s *cloudTasksGRPC) BatchDeleteTasks(_ context.Context, req *cloudtaskspb.BatchDeleteTasksRequest) (*longrunningpb.Operation, error) {
	run, refused := ctBatchDelete(req.GetParent(), req.GetNames())
	return ctBatchProto(req.GetParent(), req.GetRequestId(), run, refused)
}

// ctBatchProto runs a batch on the queue named queueName as the operation of
// its location.
func ctBatchProto(queueName, requestID string, run func() Operation, refused *ctError) (*longrunningpb.Operation, error) {
	if refused != nil {
		return nil, refused.grpc()
	}
	parts := strings.Split(queueName, "/")
	if len(parts) != 6 || parts[0] != "projects" || parts[2] != "locations" || parts[4] != "queues" {
		return nil, ctInvalidArgument("parent %q is not projects/PROJECT_ID/locations/LOCATION_ID/queues/QUEUE_ID", queueName).grpc()
	}
	return grpcOperationFromStored(ctBatchOperation(parts[1], parts[3], requestID, run))
}

func (s *cloudTasksGRPC) GetCmekConfig(context.Context, *cloudtaskspb.GetCmekConfigRequest) (*cloudtaskspb.CmekConfig, error) {
	return nil, status.Errorf(codes.Unimplemented, "the simulator serves no cloudtasks cmekConfig: %s", ctCmekUnservedWhy)
}

func (s *cloudTasksGRPC) UpdateCmekConfig(context.Context, *cloudtaskspb.UpdateCmekConfigRequest) (*cloudtaskspb.CmekConfig, error) {
	return nil, status.Errorf(codes.Unimplemented, "the simulator serves no cloudtasks cmekConfig: %s", ctCmekUnservedWhy)
}
