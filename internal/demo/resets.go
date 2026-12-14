package demo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Resets say when the public demo's town starts afresh: a while after it was
// fresh, or sooner if its history grows past a size. Strangers can only do so
// much to a town that is never older than half an hour, and the disk of a
// small container never fills up.
type Resets struct {
	Every      time.Duration // 0: never because of time
	MaxHistory int64         // bytes in the history folder; 0: no limit
}

// On says whether the town ever starts afresh.
func (r Resets) On() bool { return r.Every > 0 || r.MaxHistory > 0 }

// ResetsFromEnv reads RESET_EVERY (a time such as 30m, or 0 for never) and
// RESET_HISTORY_MB (a size in MB, a million bytes, as the page counts them, or 0 for no limit). In public mode they are
// 30m and 64 unless set; otherwise unset means never.
func ResetsFromEnv(getenv func(string) string, public bool) (Resets, error) {
	var r Resets
	if public {
		r = Resets{Every: 30 * time.Minute, MaxHistory: 64_000_000}
	}
	if v := strings.TrimSpace(getenv("RESET_EVERY")); v != "" {
		d, err := time.ParseDuration(v)
		if v == "0" {
			d, err = 0, nil
		}
		if err != nil || (d != 0 && d < 10*time.Second) {
			return Resets{}, fmt.Errorf("RESET_EVERY should be a time such as 30m, at least 10s, or 0 for never, not %q", v)
		}
		r.Every = d
	}
	if v := strings.TrimSpace(getenv("RESET_HISTORY_MB")); v != "" {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || n < 0 {
			return Resets{}, fmt.Errorf("RESET_HISTORY_MB should be a whole number of MB, or 0 for no limit, not %q", v)
		}
		r.MaxHistory = n * 1_000_000
	}
	return r, nil
}

// Due says why a town that was fresh at born should start afresh at now, with
// a history of history bytes, or "" if it shouldn't yet.
func (r Resets) Due(born, now time.Time, history int64) string {
	if r.Every > 0 && now.Sub(born) >= r.Every {
		return fmt.Sprintf("it has run for %v", r.Every)
	}
	if r.MaxHistory > 0 && history > r.MaxHistory {
		return fmt.Sprintf("its history has grown to %d bytes, past the limit of %d", history, r.MaxHistory)
	}
	return ""
}

// next is how long until the town starts afresh because of its age, or -1 if
// it never does.
func (r Resets) next(born, now time.Time) time.Duration {
	if r.Every == 0 {
		return -1
	}
	return max(0, r.Every-now.Sub(born))
}

// bornFile, in the live town, holds when it was copied fresh.
const bornFile = "born"

// Town keeps the demo's town: Fresh is the one baked into the image, which is
// never changed, and Live a copy of it that Run runs. When a reset is due, Run
// is stopped, Live thrown away and copied again from Fresh, and Run started
// again. The gate tells the page when the next reset is, and which town it is
// (GET /api/fresh), so an open page can follow the town to its next life.
type Town struct {
	Fresh, Live string
	Resets      Resets
	Gate        *Gate
	Log         *slog.Logger
	// Run runs everything on the live town until ctx ends (the supervisor).
	Run func(ctx context.Context) error
	// Prepare, if set, is called before each Run, once the live town is in place.
	Prepare func() error
	// Look is how often the size of the history is measured (default 5s).
	Look time.Duration
	// Now tells the time (default time.Now). A field, so tests can pretend.
	Now func() time.Time
}

// Keep runs the town until ctx ends, starting it afresh whenever a reset is due.
func (t *Town) Keep(ctx context.Context) error {
	if t.Now == nil {
		t.Now = time.Now
	}
	if t.Look == 0 {
		t.Look = 5 * time.Second
	}
	for {
		born, err := t.place()
		if err != nil {
			return err
		}
		if t.Prepare != nil {
			if err := t.Prepare(); err != nil {
				return err
			}
		}
		if t.Resets.On() {
			t.Gate.setTown(born, t.Resets, t.Now)
		}
		why, err := t.runUntilDue(ctx, born)
		if err != nil || ctx.Err() != nil {
			return err
		}
		t.Log.Info("starting a fresh town", "because", why)
		t.Gate.SetReady(false, "starting a fresh town")
		if err := os.RemoveAll(t.Live); err != nil {
			return err
		}
	}
}

// runUntilDue runs the town until a reset is due, and says why it is.
func (t *Town) runUntilDue(ctx context.Context, born time.Time) (string, error) {
	rctx, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- t.Run(rctx) }()
	tick := time.NewTicker(t.Look)
	defer tick.Stop()
	for {
		select {
		case err := <-ended:
			if err == nil && ctx.Err() == nil {
				err = errors.New("the town stopped by itself")
			}
			return "", err
		case <-ctx.Done():
			return "", <-ended
		case <-tick.C:
		}
		if !t.Resets.On() {
			continue
		}
		var size int64
		if t.Resets.MaxHistory > 0 {
			size = folderSize(filepath.Join(t.Live, "history"))
		}
		if why := t.Resets.Due(born, t.Now(), size); why != "" {
			stop() // Run stops everything in order: Postgres last, with a checkpoint
			if err := <-ended; err != nil {
				return "", err
			}
			return why, nil
		}
	}
}

// place makes sure there is a live town: the one there is, if it isn't due for
// a reset already, otherwise a fresh copy. It says when that town was fresh.
func (t *Town) place() (time.Time, error) {
	now := t.Now()
	if _, err := os.Stat(t.Live); err == nil {
		born := now
		if b, err := os.ReadFile(filepath.Join(t.Live, bornFile)); err == nil {
			if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b))); err == nil {
				born = parsed
			}
		}
		// Only age counts here: the history is measured while the town runs.
		if !t.Resets.On() || t.Resets.Due(born, now, 0) == "" {
			return born, writeBorn(t.Live, born)
		}
		t.Log.Info("the kept town is due for a fresh start", "fresh at", born)
		if err := os.RemoveAll(t.Live); err != nil {
			return time.Time{}, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, err
	}
	// Copied under another name first, so a half copy is never taken for a town.
	tmp := t.Live + ".copying"
	if err := os.RemoveAll(tmp); err != nil {
		return time.Time{}, err
	}
	t.Gate.SetReady(false, "copying the baked town")
	if err := CopyTree(t.Fresh, tmp); err != nil {
		return time.Time{}, fmt.Errorf("copying the baked town: %w", err)
	}
	if err := writeBorn(tmp, now); err != nil {
		return time.Time{}, err
	}
	return now, os.Rename(tmp, t.Live)
}

func writeBorn(dir string, born time.Time) error {
	return os.WriteFile(filepath.Join(dir, bornFile), []byte(born.UTC().Format(time.RFC3339Nano)+"\n"), 0o600)
}

// folderSize adds up the sizes of the files in a folder. A file that goes away
// while it looks is left out.
func folderSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// CopyTree copies the folder from to a new folder to, with every folder, file
// and symbolic link in it, keeping their permissions. Postgres refuses a data
// folder that anybody else may read. (Owners stay as they are: in the demo
// image the same user owns both.)
func CopyTree(from, to string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if err := os.Mkdir(dst, 0o700); err != nil {
				return err
			}
			return os.Chmod(dst, info.Mode().Perm())
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		case d.Type().IsRegular():
			return copyFile(p, dst, info.Mode().Perm())
		}
		return fmt.Errorf("%s is neither a folder, a file nor a link", p)
	})
}

func copyFile(from, to string, perm fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(to, perm)
}
