package message

import (
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/providers/google"
	"charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"
)

func TestReasoningMetadataSurvivesStreamingAndReplay(t *testing.T) {
	m := Message{Role: Assistant}
	data := &openai.ResponsesReasoningMetadata{ItemID: "reasoning-item"}
	m.SetReasoningResponsesData(data)
	m.AppendThoughtSignature("gemini", "tool-1")
	m.AppendReasoningSignature("claude")
	m.AppendReasoningContent("thought")
	m.AddToolCall(ToolCall{ID: "tool-1", Name: "example"})
	m.FinishThinking()

	encoded, err := marshalParts(m.Parts)
	require.NoError(t, err)
	m.Parts, err = unmarshalParts(encoded)
	require.NoError(t, err)
	require.NotZero(t, m.ReasoningContent().FinishedAt)
	reasoning := m.ToAIMessage()[0].Content[0].(fantasy.ReasoningPart)
	require.Equal(t, "thought", reasoning.Text)
	require.Equal(t, "claude", anthropic.GetReasoningMetadata(reasoning.ProviderOptions).Signature)
	require.Equal(t, &google.ReasoningMetadata{Signature: "gemini", ToolID: "tool-1"}, reasoning.ProviderOptions[google.Name])
	require.Equal(t, data, reasoning.ProviderOptions[openai.Name])
}

func TestResponsesMetadataCanBeReplayedWithoutReasoningText(t *testing.T) {
	m := Message{Role: Assistant}
	m.SetReasoningResponsesData(&openai.ResponsesReasoningMetadata{ItemID: "encrypted-reasoning"})
	m.FinishThinking()

	require.Len(t, m.ToAIMessage()[0].Content, 1)
	part := m.ToAIMessage()[0].Content[0].(fantasy.ReasoningPart)
	require.Empty(t, part.Text)
	require.Equal(t, "encrypted-reasoning", openai.GetReasoningMetadata(part.ProviderOptions).ItemID)
}
