package web

import (
	"context"
	"path/filepath"

	"hespera/internal/pathguard"
)

// mediaRootState is what the pages say about the media folder. The folder is
// resolved once at start (resolveEffectiveConfig), so a saved change shows
// here until Hespera is restarted: without it the pages kept naming the old
// folder and the change looked lost.
type mediaRootState struct {
	Current string // the folder in force
	Next    string // the folder in force after a restart, "" when it is the same
	// Unusable is a saved folder that isn't there now (an unplugged drive);
	// Hespera started on the default instead.
	Unusable string
	// Outside names the libraries that Next doesn't hold: they stop working
	// after the restart.
	Outside []string
	// AppMode: closing the window is how this Hespera is restarted.
	AppMode bool
}

// Field is what the settings box shows: the folder last saved.
func (s mediaRootState) Field() string {
	switch {
	case s.Next != "":
		return s.Next
	case s.Unusable != "":
		return s.Unusable
	}
	return s.Current
}

func (h *Handler) mediaRootStatus(ctx context.Context) mediaRootState {
	s := mediaRootState{Current: h.cfg.MediaRoot, AppMode: h.appMode}
	next := h.defaultMediaRoot
	if saved := h.appSetting(ctx, "media_root"); saved != "" {
		if validateMediaFolder(saved) == nil {
			next = saved
		} else {
			s.Unusable = saved
		}
	}
	if filepath.Clean(next) == filepath.Clean(s.Current) {
		return s
	}
	s.Next = next
	libs, err := h.loadLibraryList(ctx)
	if err != nil {
		return s
	}
	for _, l := range libs {
		if !pathguard.WithinRoot(l.RootPath, next) {
			s.Outside = append(s.Outside, l.Name)
		}
	}
	return s
}
