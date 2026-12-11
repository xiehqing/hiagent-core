package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateCompactionOptions(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts Options
		want string
	}{
		{name: "defaults"},
		{name: "explicit zero tail", opts: Options{Compaction: &CompactionOptions{TailTokens: new(int64(0))}}},
		{name: "valid percentage", opts: Options{AutoSummarizeThreshold: new(99)}},
		{name: "zero percentage", opts: Options{AutoSummarizeThreshold: new(0)}, want: "auto_summarize_threshold"},
		{name: "full percentage", opts: Options{AutoSummarizeThreshold: new(100)}, want: "auto_summarize_threshold"},
		{name: "negative tail", opts: Options{Compaction: &CompactionOptions{TailTokens: new(int64(-1))}}, want: "tail_tokens"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Options: &tt.opts}
			err := cfg.validateCompaction()
			if tt.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.want)
			}
		})
	}
}
