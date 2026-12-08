package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sbouchardet/pr-herdr/internal/herdr"
)

func TestWhilePaneBusyRetriesUntilTheShellIsFree(t *testing.T) {
	tries := 0
	err := whilePaneBusy(context.Background(), time.Second, time.Millisecond, func() error {
		tries++
		if tries < 3 {
			return herdr.ErrPaneBusy
		}
		return nil
	})
	if err != nil || tries != 3 {
		t.Fatalf("tries %d, err %v", tries, err)
	}
}

func TestWhilePaneBusyGivesUpAfterTheTimeout(t *testing.T) {
	err := whilePaneBusy(context.Background(), 20*time.Millisecond, time.Millisecond, func() error {
		return herdr.ErrPaneBusy
	})
	if !errors.Is(err, herdr.ErrPaneBusy) {
		t.Fatalf("got %v", err)
	}
}

func TestWhilePaneBusyReturnsOtherErrorsAtOnce(t *testing.T) {
	boom, tries := errors.New("agent_start_timeout"), 0
	err := whilePaneBusy(context.Background(), time.Second, time.Millisecond, func() error {
		tries++
		return boom
	})
	if err != boom || tries != 1 {
		t.Fatalf("tries %d, err %v", tries, err)
	}
}
