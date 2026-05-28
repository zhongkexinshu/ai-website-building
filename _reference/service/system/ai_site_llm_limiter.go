package system

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/volcengine/volcengine-go-sdk/service/arkruntime"
	arkmodel "github.com/volcengine/volcengine-go-sdk/service/arkruntime/model"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/model/responses"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/utils"
)

const (
	aiSiteLLMMaxConcurrency = 4
	aiSiteLLMStartGap       = 3 * time.Second
	aiSiteLLMBurstRetries   = 4
)

var (
	aiSiteLLMSlots     = make(chan struct{}, aiSiteLLMMaxConcurrency)
	aiSiteLLMStartMu   sync.Mutex
	aiSiteLLMLastStart time.Time
)

func acquireAISiteLLMSlot(ctx context.Context) (func(), error) {
	select {
	case aiSiteLLMSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if err := paceAISiteLLMRequestStart(ctx); err != nil {
		<-aiSiteLLMSlots
		return nil, err
	}

	return func() {
		<-aiSiteLLMSlots
	}, nil
}

func paceAISiteLLMRequestStart(ctx context.Context) error {
	aiSiteLLMStartMu.Lock()
	defer aiSiteLLMStartMu.Unlock()

	if !aiSiteLLMLastStart.IsZero() {
		if wait := time.Until(aiSiteLLMLastStart.Add(aiSiteLLMStartGap)); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	aiSiteLLMLastStart = time.Now()
	return nil
}

func createAISiteResponses(ctx context.Context, client *arkruntime.Client, req *responses.ResponsesRequest) (*responses.ResponseObject, error) {
	var lastErr error
	for attempt := 0; attempt <= aiSiteLLMBurstRetries; attempt++ {
		release, err := acquireAISiteLLMSlot(ctx)
		if err != nil {
			return nil, err
		}
		resp, err := client.CreateResponses(ctx, req)
		release()
		if err == nil {
			return resp, nil
		}
		if !isAISiteRequestBurstError(err) {
			return nil, err
		}
		lastErr = err
		if waitErr := waitAISiteLLMBurstRetry(ctx, attempt); waitErr != nil {
			return nil, waitErr
		}
	}
	return nil, lastErr
}

func createAISiteResponsesStream(ctx context.Context, client *arkruntime.Client, req *responses.ResponsesRequest) (*utils.ResponsesStreamReader, func(), error) {
	var lastErr error
	for attempt := 0; attempt <= aiSiteLLMBurstRetries; attempt++ {
		release, err := acquireAISiteLLMSlot(ctx)
		if err != nil {
			return nil, nil, err
		}
		stream, err := client.CreateResponsesStream(ctx, req)
		if err == nil {
			return stream, release, nil
		}
		release()
		if !isAISiteRequestBurstError(err) {
			return nil, nil, err
		}
		lastErr = err
		if waitErr := waitAISiteLLMBurstRetry(ctx, attempt); waitErr != nil {
			return nil, nil, waitErr
		}
	}
	return nil, nil, lastErr
}

func createAISiteChatCompletion(ctx context.Context, client *arkruntime.Client, req arkmodel.ChatRequest) (arkmodel.ChatCompletionResponse, error) {
	var lastErr error
	for attempt := 0; attempt <= aiSiteLLMBurstRetries; attempt++ {
		release, err := acquireAISiteLLMSlot(ctx)
		if err != nil {
			return arkmodel.ChatCompletionResponse{}, err
		}
		resp, err := client.CreateChatCompletion(ctx, req)
		release()
		if err == nil {
			return resp, nil
		}
		if !isAISiteRequestBurstError(err) {
			return arkmodel.ChatCompletionResponse{}, err
		}
		lastErr = err
		if waitErr := waitAISiteLLMBurstRetry(ctx, attempt); waitErr != nil {
			return arkmodel.ChatCompletionResponse{}, waitErr
		}
	}
	return arkmodel.ChatCompletionResponse{}, lastErr
}

func isAISiteRequestBurstError(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "RequestBurstTooFast") ||
		strings.Contains(text, "ServerOverloaded") ||
		strings.Contains(text, "System protection triggered by request burst")
}

func waitAISiteLLMBurstRetry(ctx context.Context, attempt int) error {
	delay := time.Duration(1<<attempt) * 10 * time.Second
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
