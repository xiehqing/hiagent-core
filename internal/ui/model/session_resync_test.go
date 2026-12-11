package model

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/message"
	"github.com/xiehqing/hiagent-core/internal/pubsub"
)

func TestMergeSessionEventsPreservesSnapshotAndLiveChanges(t *testing.T) {
	missed := message.Message{ID: "missed-while-disconnected", UpdatedAt: 3}
	streaming := message.Message{ID: "streaming", UpdatedAt: 4}
	deleted := message.Message{ID: "deleted", UpdatedAt: 4}
	created := message.Message{ID: "created", UpdatedAt: 5}
	finished := message.Message{ID: streaming.ID, UpdatedAt: 6}
	snapshot := []message.Message{missed, streaming, deleted}
	events := []pubsub.Event[message.Message]{
		{Type: pubsub.UpdatedEvent, Payload: message.Message{ID: missed.ID, UpdatedAt: 2}},
		{Type: pubsub.CreatedEvent, Payload: streaming},
		{Type: pubsub.CreatedEvent, Payload: created},
		{Type: pubsub.UpdatedEvent, Payload: finished},
		{Type: pubsub.DeletedEvent, Payload: deleted},
	}
	require.Equal(t, []message.Message{missed, finished, created}, mergeSessionEvents(snapshot, events))
}
