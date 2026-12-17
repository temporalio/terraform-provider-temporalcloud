// The MIT License
//
// Copyright (c) 2023 Temporal Technologies Inc.  All rights reserved.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

package client

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	cloudservicev1 "go.temporal.io/cloud-sdk/api/cloudservice/v1"
	operationv1 "go.temporal.io/cloud-sdk/api/operation/v1"
	"go.temporal.io/cloud-sdk/cloudclient"
)

// Client is a cloudclient for the Temporal Cloud API.
type Client struct {
	*cloudclient.Client
}

func NewConnectionWithAPIKey(addrStr string, allowInsecure bool, apiKey string, version string) (*Client, error) {
	userAgentProject := "terraform-provider-temporalcloud"
	if version != "" {
		userAgentProject = fmt.Sprintf("%s/%s", userAgentProject, version)
	}

	var cClient *cloudclient.Client
	var err error
	cClient, err = cloudclient.New(cloudclient.Options{
		HostPort:      addrStr,
		APIKey:        apiKey,
		AllowInsecure: allowInsecure,
		UserAgent:     userAgentProject,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to connect: %v", err)
	}

	return &Client{cClient}, nil
}

const (
	// defaultOperationPollInterval is how often a pending operation is polled.
	defaultOperationPollInterval = 1 * time.Second
	// defaultPropagationRetryInterval is the pause after a PermissionDenied or NotFound
	// status read while a create/delete permission change propagates.
	defaultPropagationRetryInterval = 2 * time.Second
	// defaultPropagationMaxRetries keeps the wait short (about 15 seconds including
	// polling) instead of waiting three minutes for a permission that may genuinely
	// be missing. A persistent PermissionDenied after the window is reported as such.
	defaultPropagationMaxRetries = 5
)

// awaitAsyncOperationConfig controls polling of an async operation and the retry
// window for a status read that is still denied while permissions propagate.
type awaitAsyncOperationConfig struct {
	PollInterval             time.Duration
	PropagationRetryInterval time.Duration
	PropagationMaxRetries    int
}

// defaultAwaitAsyncOperationConfig returns the production polling configuration.
func defaultAwaitAsyncOperationConfig() awaitAsyncOperationConfig {
	return awaitAsyncOperationConfig{
		PollInterval:             defaultOperationPollInterval,
		PropagationRetryInterval: defaultPropagationRetryInterval,
		PropagationMaxRetries:    defaultPropagationMaxRetries,
	}
}

func AwaitAsyncOperation(ctx context.Context, cloudclient *Client, op *operationv1.AsyncOperation) error {
	if op == nil {
		return fmt.Errorf("failed to await response: nil operation")
	}
	return awaitAsyncOperationWithConfig(ctx, func(ctx context.Context, req *cloudservicev1.GetAsyncOperationRequest) (*cloudservicev1.GetAsyncOperationResponse, error) {
		return cloudclient.CloudService().GetAsyncOperation(ctx, req)
	}, op, defaultAwaitAsyncOperationConfig())
}

func awaitAsyncOperationWithConfig(
	ctx context.Context,
	getOperation func(context.Context, *cloudservicev1.GetAsyncOperationRequest) (*cloudservicev1.GetAsyncOperationResponse, error),
	op *operationv1.AsyncOperation,
	config awaitAsyncOperationConfig,
) error {
	ctx = tflog.SetField(ctx, "operation_id", op.Id)
	ticker := time.NewTicker(config.PollInterval)
	defer ticker.Stop()
	propagationRetries := 0
	for {
		select {
		case <-ticker.C:
			statusResp, err := getOperation(ctx, &cloudservicev1.GetAsyncOperationRequest{
				AsyncOperationId: op.Id,
			})
			if err != nil {
				code := status.Code(err)
				if code == codes.PermissionDenied || code == codes.NotFound {
					if propagationRetries < config.PropagationMaxRetries {
						propagationRetries++
						tflog.Debug(ctx, "operation status not readable yet, retrying", map[string]any{
							"attempt":  propagationRetries,
							"retry_in": config.PropagationRetryInterval.String(),
							"code":     code.String(),
						})
						select {
						case <-time.After(config.PropagationRetryInterval):
							continue
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return fmt.Errorf(
						"failed to query async operation status after %d attempts over %s: the permission change may still be propagating, or the service account is not authorized for this operation: %w",
						propagationRetries+1,
						config.PropagationRetryInterval*time.Duration(config.PropagationMaxRetries),
						err,
					)
				}
				return fmt.Errorf("failed to query async operation status: %w", err)
			}
			propagationRetries = 0
			newOp := statusResp.GetAsyncOperation()
			tflog.Debug(ctx, "responded with state", map[string]any{
				"state": newOp.GetState(),
			})

			// https://github.com/temporalio/api-cloud/blob/main/temporal/api/cloud/operation/v1/message.proto#L15
			switch newOp.GetState() {
			case operationv1.AsyncOperation_STATE_PENDING:
				fallthrough
			case operationv1.AsyncOperation_STATE_IN_PROGRESS:
				tflog.Debug(ctx, "retrying in 1 second", map[string]any{
					"state": newOp.GetState(),
				})
				continue
			case operationv1.AsyncOperation_STATE_FAILED:
				tflog.Debug(ctx, "request failed")
				return errors.New(newOp.GetFailureReason())
			case operationv1.AsyncOperation_STATE_CANCELLED:
				tflog.Debug(ctx, "request cancelled")
				return errors.New("request cancelled")
			case operationv1.AsyncOperation_STATE_FULFILLED:
				tflog.Debug(ctx, "request fulfilled, terminating loop")
				return nil
			default:
				tflog.Warn(ctx, "unknown state, continuing", map[string]any{
					"state": newOp.GetState(),
				})
				continue
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
