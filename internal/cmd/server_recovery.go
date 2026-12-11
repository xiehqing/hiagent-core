package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/xiehqing/hiagent-core/internal/client"
	"github.com/xiehqing/hiagent-core/internal/config"
	"github.com/xiehqing/hiagent-core/internal/version"
)

func ensureServer(ctx context.Context, c *client.Client, host *url.URL, checkVersion bool) error {
	if host.Scheme != "unix" && host.Scheme != "npipe" {
		return nil
	}
	address := host.Scheme + "://" + host.Host
	logDir := filepath.Join(config.GlobalCacheDir(), "server-"+safeNameRegexp.ReplaceAllString(address, "_"))
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(logDir, "start.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := waitServerCondition(ctx, func() (bool, error) { return tryServerLock(lock) }); err != nil {
		return fmt.Errorf("failed to acquire server startup lock: %w", err)
	}

	probe, stopProbe := context.WithTimeout(ctx, time.Second)
	running, err := c.VersionInfo(probe)
	stopProbe()
	if err == nil {
		if !checkVersion || running.Version == version.Version {
			return nil
		}
		slog.Info("Server version mismatch, restarting", "server", running.Version, "client", version.Version)
		stopCtx, cancelStop := context.WithTimeout(ctx, time.Second)
		err := c.ShutdownServer(stopCtx)
		cancelStop()
		if err != nil {
			return err
		}
		if err := waitServerCondition(ctx, func() (bool, error) {
			probe, cancelProbe := context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancelProbe()
			return serverNotListening(c.Health(probe)), nil
		}); err != nil {
			return fmt.Errorf("old server still holds its address: %w", err)
		}
	} else if !serverNotListening(err) {
		return err
	}

	if host.Scheme == "unix" {
		if info, err := os.Lstat(host.Host); err == nil {
			if info.Mode()&os.ModeSocket == 0 {
				return fmt.Errorf("server address is occupied by a file: %s", host.Host)
			}
			if err := os.Remove(host.Host); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := startDetachedServer(ctx, address, logDir); err != nil {
		return err
	}
	if err := waitServerCondition(ctx, func() (bool, error) {
		probe, cancelProbe := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancelProbe()
		return c.Health(probe) == nil, nil
	}); err != nil {
		return fmt.Errorf("failed to start server: %w", err)
	}
	return nil
}

func serverNotListening(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

func waitServerCondition(ctx context.Context, check func() (bool, error)) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		ready, err := check()
		if ready || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return ctx.Err()
}
