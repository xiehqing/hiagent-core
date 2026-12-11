package appsdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/message"
)

func TestAppRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSDKTestReply(w, "SDK answer")
	}))
	t.Cleanup(model.Close)
	app := newSDKTestApp(t, ctx, model.URL)
	res, err := app.SubmitMessage(ctx, "Hello", "appsdk-test-run", false)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, "SDK answer", res.Response.Content.Text())
}

type RunResponse struct {
	result *fantasy.AgentResult
	err    error
}

func TestNew(t *testing.T) {
	var opts = []Option{
		WithWorkDir("C:\\projectData\\biddata\\ceshi\\bid\\extract"),
		WithSkipPermissionRequests(true),
		WithDebug(false),
		WithSelectedProvider("deepseek"),
		WithSelectedModel("deepseek-reasoner"),
	}
	app, err := New(context.Background(), nil, opts...)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer app.Shutdown()

	done := make(chan RunResponse, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	sessionID := "appsdk-test-new"
	prompt := "你好"

	go func(ctx context.Context, sessionID, prompt string) {
		result, err := app.SubmitMessage(ctx, prompt, sessionID, false)
		if err != nil {
			done <- RunResponse{
				err: fmt.Errorf("failed to start agent processing stream: %w", err),
			}
			return
		}
		done <- RunResponse{
			result: result,
		}
	}(ctx, sessionID, prompt)

	messageEvents := app.SubscribeMessage(ctx)
	streamFinished := false

	for {
		select {
		case res := <-done:
			if res.err != nil {
				if streamFinished && errors.Is(res.err, context.Canceled) {
					return
				}
				fmt.Println(res.err)
				return
			}
			fmt.Println(res.result)
			return
		case event := <-messageEvents:
			msg := event.Payload
			if msg.SessionID != sessionID || msg.Role != message.Assistant {
				continue
			}

			s, _ := json.Marshal(msg)
			fmt.Println(string(s))
			if msg.IsFinished() {
				streamFinished = true
				cancel()
			}
		case <-ctx.Done():
			if !streamFinished {
				fmt.Println("ctx done")
			}
			return
		}
	}
}

func TestApi(t *testing.T) {
	pds, err := DefaultProviders("")
	if err != nil {
		t.Error(err)
		return
	}
	t.Log(pds)
}
