package main

import (
	"context"
	"fmt"
	"time"

	"github.com/grafana/loki/pkg/push"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

type lokiWriteClient struct {
	client  push.PusherClient
	timeout time.Duration
}

func newLokiWriteClient(server string, timeout time.Duration) (lokiWriteClient, error) {
	grpcClient, err := grpc.NewClient(*lokiServer,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return lokiWriteClient{}, fmt.Errorf(
			"failed to create gRPC client for server %s: %w",
			server,
			err,
		)
	}

	return lokiWriteClient{
		client:  push.NewPusherClient(grpcClient),
		timeout: timeout,
	}, nil
}

func (l lokiWriteClient) write(entry logEntry) error {
	ctx, cancel := context.WithTimeout(context.Background(), l.timeout)
	defer cancel()

	if *lokiTenantID != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "X-Scope-OrgID", *lokiTenantID)
	}

	_, err := loki.client.Push(ctx, &push.PushRequest{
		Streams: []push.Stream{entry.marshal()},
	})
	if err != nil {
		return err
	}

	return nil
}
