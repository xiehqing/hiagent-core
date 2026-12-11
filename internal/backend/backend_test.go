package backend

import (
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/proto"
)

func TestWorkspaceRegistrationRetriesReuseWorkspace(t *testing.T) {
	t.Setenv("HIAGENT_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	b := New(t.Context(), config.NewTestStore(nil), nil)
	args := proto.Workspace{Path: t.TempDir(), RegistrationID: uuid.NewString(), Driver: "sqlite"}
	args.DataDir = filepath.Join(t.TempDir(), "custom-data")
	ws, first, err := b.CreateWorkspace(args)
	require.NoError(t, err)
	t.Cleanup(func() { b.DeleteWorkspace(ws.ID) })
	require.Equal(t, args.RegistrationID, first.ID)
	require.Equal(t, args.DataDir, first.DataDir)

	same, retried, err := b.CreateWorkspace(args)
	require.NoError(t, err)
	require.Same(t, ws, same)
	require.Equal(t, first.ID, retried.ID)
	require.Len(t, b.ListWorkspaces(), 1)

	args.Driver = "mysql"
	_, _, err = b.CreateWorkspace(args)
	require.ErrorIs(t, err, ErrWorkspaceRegistration)
}
