package app

import (
	"context"
	"os"
	"path/filepath"
	"time"

	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/state"
	"github.com/Obedience-Corp/festival-installer/internal/state/lock"
)

const codexNoticeLockTimeout = 15 * time.Second

type CodexNoticeAck struct {
	Acknowledged bool `json:"acknowledged"`
}

// AcknowledgeCodexNotice clears the pending Codex flag under the installer's
// lock. Only the caller that cleared it gets Acknowledged, so the app shows
// the notice at most once. The disabled preference does not apply: Codex's
// hooks are reconciled either way.
func AcknowledgeCodexNotice(ctx context.Context) (CodexNoticeAck, error) {
	var ack CodexNoticeAck
	if err := ctx.Err(); err != nil {
		return ack, err
	}
	if os.Geteuid() == 0 {
		return ack, errpkg.New("E_CODEX_NOTICE_ROOT", "Run festival setup codex-notice as your normal user, without sudo.")
	}
	home, err := state.Home(ctx)
	if err != nil {
		return ack, err
	}
	integrationMu.Lock()
	defer integrationMu.Unlock()
	l, err := lock.NewFileLock(home)
	if err != nil {
		return ack, err
	}
	release, err := l.Acquire(ctx, codexNoticeLockTimeout)
	if err != nil {
		return ack, err
	}
	defer func() { _ = release() }()
	f, st, err := readShimState(filepath.Join(home, shimStateName))
	if err != nil {
		return ack, errpkg.Wrap("E_CODEX_NOTICE_STATE", err, "read "+shimStateName)
	}
	if !st.CodexHooksPending {
		return ack, nil
	}
	st.CodexHooksPending = false
	if st.empty() {
		if err := os.Remove(f.Path); err != nil && !os.IsNotExist(err) {
			return ack, errpkg.Wrap("E_CODEX_NOTICE_STATE", err, "remove "+shimStateName)
		}
	} else if err := writeShimState(ctx, f, st, home); err != nil {
		return ack, errpkg.Wrap("E_CODEX_NOTICE_STATE", err, "write "+shimStateName)
	}
	ack.Acknowledged = true
	return ack, nil
}
