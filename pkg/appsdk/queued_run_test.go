package appsdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/db"
	"github.com/xiehqing/hiagent-core/internal/message"
)

func TestSubmitMessageWaitsForOwnQueuedTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	activeStarted, activeCanceled := make(chan struct{}), make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid model request", http.StatusBadRequest)
			return
		}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"title","object":"chat.completion","model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"SDK test"},"finish_reason":"stop"}]}`)
			return
		}
		var prompt string
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "user" {
				_ = json.Unmarshal(req.Messages[i].Content, &prompt)
				break
			}
		}
		if prompt == "first" {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if prompt == "cancel active prompt" {
			close(activeStarted)
			<-r.Context().Done()
			close(activeCanceled)
			return
		}
		writeSDKTestReply(w, "answer to "+prompt)
	}))
	t.Cleanup(model.Close)
	sdk := newSDKTestApp(t, ctx, model.URL)

	const sessionID = "sdk-queued-session"
	events := sdk.SubscribeMessage(ctx)
	type outcome struct {
		result *fantasy.AgentResult
		err    error
	}
	submit := func(ctx context.Context, prompt string) <-chan outcome {
		done := make(chan outcome, 1)
		go func() {
			result, err := sdk.SubmitMessage(ctx, prompt, sessionID, false)
			done <- outcome{result, err}
		}()
		return done
	}
	await := func(done <-chan outcome) outcome {
		t.Helper()
		select {
		case result := <-done:
			return result
		case <-ctx.Done():
			t.Fatal("timed out waiting for SDK result")
			return outcome{}
		}
	}
	first := submit(ctx, "first")
	select {
	case <-started:
	case result := <-first:
		t.Fatalf("first request returned before the model was released: %v", result.err)
	case <-ctx.Done():
		t.Fatal("SDK did not reach the model")
	}
	second := submit(ctx, "second")
	coord := sdk.AppInstance.AgentCoordinator
	require.Eventually(t, func() bool { return coord.QueuedPrompts(sessionID) == 1 }, time.Second, time.Millisecond)
	select {
	case <-second:
		t.Fatal("queued SDK request returned before its turn ran")
	default:
	}
	queuedCtx, cancelQueued := context.WithCancel(ctx)
	defer cancelQueued()
	canceled := submit(queuedCtx, "cancel this prompt")
	require.Eventually(t, func() bool { return coord.QueuedPrompts(sessionID) == 2 }, time.Second, time.Millisecond)
	cancelQueued()
	require.ErrorIs(t, await(canceled).err, context.Canceled)
	close(release)

	firstResult, secondResult := await(first), await(second)
	require.NoError(t, firstResult.err)
	require.NoError(t, secondResult.err)
	require.NotNil(t, firstResult.result)
	require.NotNil(t, secondResult.result)
	require.Equal(t, "answer to first", firstResult.result.Response.Content.Text())
	require.Equal(t, "answer to second", secondResult.result.Response.Content.Text())

	var finished []string
	for len(finished) < 2 {
		select {
		case event, ok := <-events:
			require.True(t, ok, "message subscription closed before terminal updates")
			msg := event.Payload
			if msg.SessionID == sessionID && msg.Role == message.Assistant && msg.IsFinished() {
				finished = append(finished, msg.Content().Text)
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for SDK message events")
		}
	}
	require.Equal(t, []string{"answer to first", "answer to second"}, finished)

	activeCtx, cancelActive := context.WithCancel(ctx)
	defer cancelActive()
	active := submit(activeCtx, "cancel active prompt")
	select {
	case <-activeStarted:
	case <-ctx.Done():
		t.Fatal("active SDK request did not reach the model")
	}
	cancelActive()
	require.ErrorIs(t, await(active).err, context.Canceled)
	select {
	case <-activeCanceled:
	case <-ctx.Done():
		t.Fatal("SDK cancellation did not reach the model")
	}
	require.False(t, coord.IsSessionBusy(sessionID))
}

func newSDKTestApp(t *testing.T, ctx context.Context, modelURL string, extra ...Option) *App {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.Connect(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = config.AddDataConfig(conn, config.DataConfig{WorkingDir: "global", Config: fmt.Sprintf(`{
		"providers":{"sdk-test":{"type":"openai-compat","base_url":%q,"api_key":"test","models":[{"id":"test","name":"Test","context_window":32768,"default_max_tokens":1024}]}},
		"options":{"auto_lsp":false,"disable_auto_summarize":true,"disable_provider_auto_update":true}
	}`, modelURL+"/v1")})
	require.NoError(t, err)
	opts := []Option{WithWorkDir(dir), WithSelectedProvider("sdk-test"), WithSelectedModel("test")}
	sdk, err := New(ctx, conn, append(opts, extra...)...)
	require.NoError(t, err)
	t.Cleanup(sdk.Shutdown)
	return sdk
}

func writeSDKTestReply(w http.ResponseWriter, reply string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"id\":\"completion\",\"object\":\"chat.completion.chunk\",\"model\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q}}]}\n\n", reply)
	fmt.Fprint(w, "data: {\"id\":\"completion\",\"object\":\"chat.completion.chunk\",\"model\":\"test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
}
