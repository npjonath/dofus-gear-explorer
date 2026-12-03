package updater

import (
	"context"
	"fmt"
	"path/filepath"

	"dofusdb/api/internal/release"
	"dofusdb/api/internal/store"
)

func (u *Updater) openChannel(channel string) (*source, error) {
	if channel == Stable || u.stable.channel == "" {
		return u.stable, nil
	}
	if u.beta != nil {
		return u.beta, nil
	}
	dir := filepath.Join(u.opts.DataDir, Beta)
	st, err := store.Open(filepath.Join(dir, "dofus.db"))
	if err != nil {
		return nil, fmt.Errorf("open beta catalogue: %w", err)
	}
	client := *u.stable.client
	client.Repo = release.BetaRepo
	u.beta = &source{channel: Beta, store: st, client: &client, dir: dir}
	return u.beta, nil
}

// Restore opens the last successfully selected catalogue at startup.
func (u *Updater) Restore(ctx context.Context) error {
	if u.stable.channel != "" {
		channel, err := u.stable.store.Meta(store.MetaDataChannel)
		if err != nil {
			return err
		}
		if channel == Beta {
			src, err := u.openChannel(channel)
			if err == nil {
				ds, loadErr := src.store.Load(ctx)
				if loadErr == nil && ds != nil {
					u.active = src
					u.publish(ds, src)
					return nil
				}
				err = loadErr
			}
			u.log.Warn("beta catalogue unavailable at startup; using stable", "error", err)
		}
	}
	ds, err := u.stable.store.Load(ctx)
	if err != nil {
		return fmt.Errorf("load dataset: %w", err)
	}
	u.publish(ds, u.stable)
	return nil
}

// StartSwitch activates a cached catalogue, or imports it before changing the
// active channel. An unsuccessful switch leaves the current catalogue online.
func (u *Updater) StartSwitch(channel string) error {
	if u.stable.channel == "" || (channel != Stable && channel != Beta) {
		return ErrChannel
	}
	from, err := u.begin(StateUpdating, channel, nil)
	if err != nil {
		return err
	}
	if channel == from.channel {
		u.end(nil)
		return nil
	}
	go func() {
		err := u.switchTo(u.ctx, channel)
		if err != nil {
			u.log.Error("catalogue switch failed", "channel", channel, "error", err)
		}
		u.end(err)
	}()
	return nil
}

func (u *Updater) switchTo(ctx context.Context, channel string) error {
	src, err := u.openChannel(channel)
	if err != nil {
		return err
	}
	ds, err := src.store.Load(ctx)
	if err != nil {
		return fmt.Errorf("load %s catalogue: %w", channel, err)
	}
	if ds == nil {
		if err := u.update(ctx, src, ""); err != nil {
			return err
		}
		ds, err = src.store.Load(ctx)
		if err != nil || ds == nil {
			return fmt.Errorf("load imported %s catalogue: %v", channel, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := u.stable.store.SetMeta(store.MetaDataChannel, channel); err != nil {
		return fmt.Errorf("save active channel: %w", err)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.publish(ds, src)
	u.active = src
	u.langImportFailed = ""
	return nil
}

// Close stops background imports before the owning process closes the stable store.
func (u *Updater) Close() error {
	u.mu.Lock()
	u.cancel()
	u.mu.Unlock()
	u.jobs.Wait()
	if u.beta != nil {
		return u.beta.store.Close()
	}
	return nil
}
