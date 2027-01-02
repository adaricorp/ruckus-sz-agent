package main

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	pb "github.com/adaricorp/ruckus-sz-proto"
	"github.com/grafana/loki/pkg/push"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

// init() in main.go parses os.Args and exits on a flag it does not know, and
// "go test" passes flags of its own. Package variables are set before any
// init() runs, so the test flags are hidden here and put back in TestMain.
var testArgs = hideTestArgs()

func hideTestArgs() []string {
	args := os.Args
	os.Args = args[:1]
	return args
}

func TestMain(m *testing.M) {
	os.Args = testArgs
	os.Exit(m.Run())
}

type receivedPush struct {
	method  string
	tenant  []string
	request *push.PushRequest
}

// fakeLoki is a gRPC server with Loki's push service. It keeps what it is sent.
type fakeLoki struct {
	received chan receivedPush
}

func (f *fakeLoki) Push(ctx context.Context, req *push.PushRequest) (*push.PushResponse, error) {
	method, _ := grpc.Method(ctx)
	md, _ := metadata.FromIncomingContext(ctx)
	f.received <- receivedPush{
		method:  method,
		tenant:  md.Get("X-Scope-OrgID"),
		request: req,
	}
	return &push.PushResponse{}, nil
}

// startFakeLoki starts the server and points the agent's own client at it.
func startFakeLoki(t *testing.T) *fakeLoki {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	fake := &fakeLoki{received: make(chan receivedPush, 1)}
	server := grpc.NewServer()
	push.RegisterPusherServer(server, fake)
	go func() {
		// Serve returns once Stop is called; a failure before that shows
		// up in the test as a push that never arrives
		_ = server.Serve(listener)
	}()
	t.Cleanup(server.Stop)

	oldServer, oldClient := *lokiServer, loki
	t.Cleanup(func() { *lokiServer, loki = oldServer, oldClient })

	*lokiServer = listener.Addr().String()
	loki, err = newLokiWriteClient(*lokiServer, 5*time.Second)
	if err != nil {
		t.Fatalf("failed to create loki client: %v", err)
	}

	return fake
}

func TestHandleEventPushesToLoki(t *testing.T) {
	fake := startFakeLoki(t)

	// Loki timestamps are compared in milliseconds because that is what an
	// event message carries
	timestamp := time.Now().Truncate(time.Millisecond)

	err := handleEvent("system-1", &pb.EventMessage{
		EventType:    proto.String("clientJoin"),
		MainCategory: proto.String("Client"),
		Severity:     proto.String("Informational"),
		Description:  proto.String(`Client "laptop" joined`),
		ApMac:        proto.String("AA:BB:CC:00:11:22"),
		Timestamp:    proto.Uint64(uint64(timestamp.UnixMilli())),
	})
	if err != nil {
		t.Fatalf("handleEvent failed: %v", err)
	}

	var got receivedPush
	select {
	case got = <-fake.received:
	default:
		t.Fatal("the server received no push")
	}

	// The path a Loki server listens on. Written out, so that the test does
	// not take it from the same package as the client
	if want := "/logproto.Pusher/Push"; got.method != want {
		t.Errorf("method = %q, want %q", got.method, want)
	}
	if len(got.tenant) != 1 || got.tenant[0] != "fake" {
		t.Errorf("X-Scope-OrgID = %q, want the default tenant", got.tenant)
	}

	if len(got.request.Streams) != 1 || len(got.request.Streams[0].Entries) != 1 {
		t.Fatalf("got %+v, want one stream with one entry", got.request.Streams)
	}
	stream := got.request.Streams[0]
	entry := stream.Entries[0]

	wantLabels := `{service="ruckus",severity="Informational",category="Client",event_type="clientJoin"}`
	if stream.Labels != wantLabels {
		t.Errorf("labels = %s, want %s", stream.Labels, wantLabels)
	}
	if want := `Client "laptop" joined`; entry.Line != want {
		t.Errorf("line = %q, want %q", entry.Line, want)
	}
	if !entry.Timestamp.Equal(timestamp) {
		t.Errorf("timestamp = %s, want %s", entry.Timestamp, timestamp)
	}

	gotMetadata := map[string]string{}
	for _, label := range entry.StructuredMetadata {
		gotMetadata[label.Name] = label.Value
	}
	for name, want := range map[string]string{
		"system_id": "system-1",
		"ap_mac":    "aa:bb:cc:00:11:22",
	} {
		if gotMetadata[name] != want {
			t.Errorf("metadata %s = %q, want %q", name, gotMetadata[name], want)
		}
	}
}
