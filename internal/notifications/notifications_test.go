package notifications_test

import (
	"context"
	"testing"

	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/notifications"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
)

func TestNotificationLifecycleAndLimits(t *testing.T) {
	db := testdb.Migrated(t)
	ctx := context.Background()
	if err := store.NewUsers().Create(ctx, db, store.CreateUserRequest{
		Address: "alice@example.com", Source: policy.SourceLocal,
	}); err != nil {
		t.Fatal(err)
	}
	svc := notifications.New(db)
	for i := 0; i < notifications.MaxPerUser+5; i++ {
		if err := svc.Create(ctx, "alice@example.com", "mail", "Title", "Body", "/mail"); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}
	items, unread, err := svc.List(ctx, "alice@example.com", 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 200 || unread != notifications.MaxPerUser {
		t.Fatalf("capped notifications: list=%d unread=%d, want 200/%d", len(items), unread, notifications.MaxPerUser)
	}
	var total int
	if err := db.Get(&total, `SELECT count(*) FROM notifications`); err != nil {
		t.Fatal(err)
	}
	if total != notifications.MaxPerUser {
		t.Errorf("stored notifications = %d, want %d", total, notifications.MaxPerUser)
	}
	id := items[0].ID
	if err := svc.MarkRead(ctx, "alice@example.com", id); err != nil {
		t.Fatal(err)
	}
	if _, unread, err = svc.List(ctx, "alice@example.com", 1); err != nil || unread != notifications.MaxPerUser-1 {
		t.Errorf("unread after mark read = %d, %v", unread, err)
	}
	if err := svc.Delete(ctx, "alice@example.com", id); err != nil {
		t.Fatal(err)
	}
	if err := svc.MarkRead(ctx, "alice@example.com", 999999); err == nil {
		t.Error("marking a missing notification read succeeded")
	}
}
