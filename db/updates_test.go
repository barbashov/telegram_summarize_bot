package db

import (
	"testing"
	"time"
)

func TestPendingUpdatesFairness(t *testing.T) {
	s := newTestDB(t)
	ctx := t.Context()
	for i := int64(1); i <= 66; i++ {
		chat := int64(42)
		if i == 66 {
			chat = 99
		}
		if err := s.QueueUpdate(ctx, i, chat, []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := s.PendingUpdates(ctx, 64)
	if err != nil || len(jobs) != 2 || jobs[0].ID != 1 || jobs[1].ID != 66 {
		t.Fatal(jobs, err)
	}
	if err := s.RetryUpdate(ctx, 1, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	jobs, err = s.PendingUpdates(ctx, 64)
	if err != nil || len(jobs) != 1 || jobs[0].ID != 66 {
		t.Fatal(jobs, err)
	}
	if err := s.FinishUpdate(ctx, 1); err != nil {
		t.Fatal(err)
	}
	jobs, err = s.PendingUpdates(ctx, 64)
	if err != nil || len(jobs) != 2 || jobs[0].ID != 2 {
		t.Fatal(jobs, err)
	}
}

func TestEditReplacesAttachmentOnce(t *testing.T) {
	s := newTestDB(t)
	ctx := t.Context()
	if err := s.AddAllowedGroup(ctx, 42, 1); err != nil {
		t.Fatal(err)
	}
	m := &Message{GroupID: 42, TgMessageID: 23, Timestamp: time.Now()}
	photos := func(key string) []PhotoRecord { return []PhotoRecord{{FileUniqueID: key, FileID: key}} }
	if err := s.AddMessageWithPhotos(ctx, m, photos("a")); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyMessageEdit(ctx, 42, 23, "edited", 100, 5, photos("b")); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyMessageEdit(ctx, 42, 23, "old", 100, 4, photos("c")); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMessageWithPhotos(ctx, m, photos("a")); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetMessageByTgID(ctx, 42, 23)
	if err != nil || stored.Text != "edited" {
		t.Fatal(stored, err)
	}
	got, err := s.GetPhotosForMessages(ctx, []int64{stored.ID})
	if err != nil || len(got[stored.ID]) != 1 || got[stored.ID][0].FileUniqueID != "b" {
		t.Fatal(got, err)
	}
}
