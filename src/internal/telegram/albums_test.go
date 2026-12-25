package telegram

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-telegram/bot/models"
)

func TestAlbumsIsolateUsersAndCollectWhileDeliveryIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := documentQueue{quiet: 2 * time.Second, incoming: make(chan documentUpdate)}
		deliveries := make(chan album)
		go q.run(ctx, func(a album) {
			select {
			case deliveries <- a:
			case <-ctx.Done():
			}
		})
		submit := func(user int64, group string, id int) string {
			return q.submit(ctx, &models.Message{
				ID: id, MediaGroupID: group, From: &models.User{ID: user}, Chat: models.Chat{ID: user},
				Document: &models.Document{FileName: "book.epub"},
			})
		}
		submit(1, "", 1)
		synctest.Wait() // The worker is blocked delivering the standalone document.
		submit(2, "album", 21)
		time.Sleep(time.Second)
		submit(3, "album", 31)
		submit(2, "album", 22)
		time.Sleep(2 * time.Second)
		if a := <-deliveries; a.key.user != 1 || len(a.docs) != 1 {
			t.Fatal("wrong standalone delivery")
		}
		sizes := map[int64]int{}
		for range 2 {
			a := <-deliveries
			sizes[a.key.user] = len(a.docs)
		}
		if sizes[2] != 2 || sizes[3] != 1 {
			t.Fatalf("books grouped across users: %v", sizes)
		}
		if got := submit(2, "album", 21); got != "" {
			t.Fatal("duplicate triggered a reply")
		}
		if got := submit(2, "album", 23); got == "" {
			t.Fatal("late document was silently lost")
		}
	})
}
