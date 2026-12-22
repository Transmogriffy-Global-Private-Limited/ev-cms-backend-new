package platformops

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestPlatformEventsAuditAndWorkerLifecycleWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	service := NewService(gormDB, config.Platform{
		EventRetention:    time.Hour,
		RealtimePoll:      10 * time.Millisecond,
		RealtimeHeartbeat: 100 * time.Millisecond,
		RealtimeBatchSize: 10,
		WorkerStaleAfter:  time.Minute,
		MaintenanceEvery:  time.Minute,
	})
	service.now = func() time.Time { return now }
	principal := auth.Principal{
		UserID: uuid.New(),
		Scope:  constants.AuthScopePlatform,
	}

	var first models.PlatformEvent
	if err := gormDB.Transaction(func(tx *gorm.DB) error {
		var emitErr error
		first, emitErr = service.Emit(tx, EventInput{
			Type:         "platform.test.created",
			ResourceType: "TEST",
			Data:         models.JSONB{"state": "CREATED"},
		})
		return emitErr
	}); err != nil {
		t.Fatalf("emit platform event: %v", err)
	}
	if first.ID == 0 || !first.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("unexpected emitted event: %#v", first)
	}
	page, err := service.ListEvents(ctx, principal, EventQuery{
		AfterID: first.ID - 1,
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("list platform events: %v", err)
	}
	if len(page.Events) != 1 || page.Events[0].ID != first.ID {
		t.Fatalf("unexpected event page: %#v", page)
	}

	audit := models.AuditLog{
		ID:        uuid.New(),
		Action:    "PLATFORM_TEST",
		Entity:    "PLATFORM_EVENT",
		EntityID:  nil,
		Details:   models.JSONB{"event_id": first.ID},
		CreatedAt: now,
	}
	if err := gormDB.Create(&audit).Error; err != nil {
		t.Fatalf("create audit record: %v", err)
	}
	auditPage, err := service.ListAudit(ctx, principal, AuditQuery{
		Action: "PLATFORM_TEST",
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("list audit records: %v", err)
	}
	if len(auditPage.Records) != 1 || auditPage.Records[0].ID != audit.ID {
		t.Fatalf("unexpected audit page: %#v", auditPage)
	}
	sameTimeAudit := models.AuditLog{
		ID:        uuid.New(),
		Action:    "PLATFORM_TEST",
		Entity:    "PLATFORM_EVENT",
		Details:   models.JSONB{"event_id": first.ID},
		CreatedAt: now,
	}
	if err := gormDB.Create(&sameTimeAudit).Error; err != nil {
		t.Fatalf("create same-time audit record: %v", err)
	}
	firstAuditPage, err := service.ListAudit(ctx, principal, AuditQuery{
		Action: "PLATFORM_TEST",
		Limit:  1,
	})
	if err != nil {
		t.Fatalf("list first audit cursor page: %v", err)
	}
	if !firstAuditPage.HasMore ||
		firstAuditPage.NextBefore == nil ||
		firstAuditPage.NextBeforeID == nil {
		t.Fatalf("missing composite audit cursor: %#v", firstAuditPage)
	}
	secondAuditPage, err := service.ListAudit(ctx, principal, AuditQuery{
		Before:   firstAuditPage.NextBefore,
		BeforeID: firstAuditPage.NextBeforeID,
		Action:   "PLATFORM_TEST",
		Limit:    1,
	})
	if err != nil {
		t.Fatalf("list second audit cursor page: %v", err)
	}
	if len(secondAuditPage.Records) != 1 ||
		secondAuditPage.Records[0].ID == firstAuditPage.Records[0].ID {
		t.Fatalf("composite cursor skipped or repeated record: %#v", secondAuditPage)
	}

	instanceKey := uuid.NewString()
	if err := service.Heartbeat(ctx, "test-worker", instanceKey); err != nil {
		t.Fatalf("record worker heartbeat: %v", err)
	}
	workers, err := service.ListWorkers(ctx, principal)
	if err != nil {
		t.Fatalf("list workers: %v", err)
	}
	found := false
	for _, worker := range workers.Workers {
		if worker.InstanceKey == instanceKey {
			found = true
			if worker.Status != "HEALTHY" {
				t.Fatalf("fresh worker status = %s, want HEALTHY", worker.Status)
			}
		}
	}
	if !found {
		t.Fatal("new worker heartbeat not listed")
	}
	ready, err := service.RequiredWorkersReady(ctx)
	if err != nil || !ready {
		t.Fatalf("fresh required worker readiness = %v, %v", ready, err)
	}

	service.now = func() time.Time { return now.Add(2 * time.Minute) }
	workers, err = service.ListWorkers(ctx, principal)
	if err != nil {
		t.Fatalf("list stale workers: %v", err)
	}
	for _, worker := range workers.Workers {
		if worker.InstanceKey == instanceKey && worker.Status != "STALE" {
			t.Fatalf("stale worker status = %s, want STALE", worker.Status)
		}
	}
	ready, err = service.RequiredWorkersReady(ctx)
	if err != nil || ready {
		t.Fatalf("stale required worker readiness = %v, %v", ready, err)
	}

	replacementInstanceKey := uuid.NewString()
	if err := service.Heartbeat(ctx, "test-worker", replacementInstanceKey); err != nil {
		t.Fatalf("record replacement worker heartbeat: %v", err)
	}
	ready, err = service.RequiredWorkersReady(ctx)
	if err != nil || !ready {
		t.Fatalf(
			"replacement instance must satisfy worker readiness despite stale peer = %v, %v",
			ready,
			err,
		)
	}
	workers, err = service.ListWorkers(ctx, principal)
	if err != nil {
		t.Fatalf("list current replacement worker: %v", err)
	}
	current, count := workerByName(workers.Workers, "test-worker")
	if count != 1 || current.InstanceKey != replacementInstanceKey || current.Status != "HEALTHY" {
		t.Fatalf("replacement must be the sole current worker projection: %#v", workers)
	}
	// A delayed heartbeat from the superseded incarnation cannot overwrite the
	// replacement's current projection.
	if err := service.Heartbeat(ctx, "test-worker", instanceKey); err != nil {
		t.Fatalf("record delayed old heartbeat: %v", err)
	}
	workers, err = service.ListWorkers(ctx, principal)
	current, count = workerByName(workers.Workers, "test-worker")
	if err != nil || count != 1 || current.InstanceKey != replacementInstanceKey {
		t.Fatalf("old heartbeat reclaimed current worker authority: %#v, %v", workers, err)
	}
	secondReplacementKey := uuid.NewString()
	if err := service.Heartbeat(ctx, "test-worker", secondReplacementKey); err != nil {
		t.Fatalf("record repeated replacement worker: %v", err)
	}
	workers, err = service.ListWorkers(ctx, principal)
	current, count = workerByName(workers.Workers, "test-worker")
	if err != nil || count != 1 || current.InstanceKey != secondReplacementKey {
		t.Fatalf("repeated restart accumulated current workers: %#v, %v", workers, err)
	}
	service.now = func() time.Time { return now.Add(4 * time.Minute) }
	workers, err = service.ListWorkers(ctx, principal)
	current, count = workerByName(workers.Workers, "test-worker")
	if err != nil || count != 1 || current.Status != "STALE" {
		t.Fatalf("stale current worker was not represented correctly: %#v, %v", workers, err)
	}

	if err := gormDB.Delete(&models.AuditLog{}, "id = ?", audit.ID).Error; err != nil {
		t.Fatalf("delete test audit: %v", err)
	}
	if err := gormDB.Delete(&models.AuditLog{}, "id = ?", sameTimeAudit.ID).Error; err != nil {
		t.Fatalf("delete same-time test audit: %v", err)
	}
	if err := gormDB.Delete(
		&models.WorkerInstance{},
		"instance_key IN ?",
		[]string{instanceKey, replacementInstanceKey, secondReplacementKey},
	).Error; err != nil {
		t.Fatalf("delete test worker: %v", err)
	}
	if err := gormDB.Delete(&models.PlatformEvent{}, "id = ?", first.ID).Error; err != nil &&
		!errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("delete test event: %v", err)
	}
}

func TestExpectedWorkerReadinessRequiresThisProcessWithPostgreSQL(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	gormDB, sqlDB, err := db.Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	defer sqlDB.Close()
	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	newService := func(specifications []WorkerSpec) *Service {
		service := NewService(gormDB, config.Platform{WorkerStaleAfter: time.Minute})
		service.now = func() time.Time { return now }
		return service.WithExpectedWorkers(specifications)
	}
	processOneMaintenance := uuid.NewString()
	processOneMail := uuid.NewString()
	service := newService([]WorkerSpec{
		{Name: "platform-maintenance", InstanceKey: processOneMaintenance, Required: true, Enabled: true},
		{Name: "mail-outbox", InstanceKey: processOneMail, Required: true, Enabled: true},
		{Name: "operational-retention", InstanceKey: uuid.NewString(), Required: false, Enabled: true},
	})
	ready, err := service.RequiredWorkersReady(ctx)
	if err != nil || ready {
		t.Fatalf("missing required workers readiness = %v, %v; want false, nil", ready, err)
	}
	if err := service.Heartbeat(ctx, "platform-maintenance", processOneMaintenance); err != nil {
		t.Fatalf("heartbeat first expected worker: %v", err)
	}
	ready, err = service.RequiredWorkersReady(ctx)
	if err != nil || ready {
		t.Fatalf("one of two required workers readiness = %v, %v; want false, nil", ready, err)
	}
	if err := service.Heartbeat(ctx, "mail-outbox", processOneMail); err != nil {
		t.Fatalf("heartbeat second expected worker: %v", err)
	}
	ready, err = service.RequiredWorkersReady(ctx)
	if err != nil || !ready {
		t.Fatalf("all expected workers readiness = %v, %v; want true, nil", ready, err)
	}
	// Failing items are an alert only: they keep their first time, survive a
	// restart, and go away at zero.
	failing := func(instance string) (metadata models.JSONB) {
		var record models.WorkerInstance
		if err := gormDB.First(&record, "instance_key = ?", instance).Error; err != nil {
			t.Fatal(err)
		}
		return record.Metadata
	}
	for index, count := range []int{2, 2, 3} {
		service.now = func() time.Time { return now.Add(time.Duration(index) * time.Second) }
		if err := service.ItemsFailing(ctx, "mail-outbox", processOneMail, count); err != nil {
			t.Fatal(err)
		}
	}
	if got := failing(processOneMail); got["failing_items"] != float64(3) || got["failing_since"] != now.Format(time.RFC3339) {
		t.Fatalf("failing items = %v", got)
	}
	ready, err = service.RequiredWorkersReady(ctx)
	if err != nil || !ready {
		t.Fatalf("readiness with failing items = %v, %v; want true, nil", ready, err)
	}
	if err := service.MarkUnhealthy(ctx, "mail-outbox", processOneMail); err != nil {
		t.Fatalf("mark expected worker unhealthy: %v", err)
	}
	ready, err = service.RequiredWorkersReady(ctx)
	if err != nil || ready {
		t.Fatalf("unhealthy required worker readiness = %v, %v; want false, nil", ready, err)
	}

	processTwoMaintenance := uuid.NewString()
	processTwoMail := uuid.NewString()
	newProcess := newService([]WorkerSpec{
		{Name: "platform-maintenance", InstanceKey: processTwoMaintenance, Required: true, Enabled: true},
		{Name: "mail-outbox", InstanceKey: processTwoMail, Required: true, Enabled: true},
		{Name: "mail-outbox-disabled", InstanceKey: uuid.NewString(), Required: true, Enabled: false},
	})
	ready, err = newProcess.RequiredWorkersReady(ctx)
	if err != nil || ready {
		t.Fatalf("previous-process workers satisfied new process readiness = %v, %v", ready, err)
	}
	if err := newProcess.Heartbeat(ctx, "platform-maintenance", processTwoMaintenance); err != nil {
		t.Fatalf("register new process maintenance worker: %v", err)
	}
	if err := newProcess.Heartbeat(ctx, "mail-outbox", processTwoMail); err != nil {
		t.Fatalf("register new process mail worker: %v", err)
	}
	if got := failing(processTwoMail); got["failing_items"] != float64(3) || got["failing_since"] != now.Format(time.RFC3339) {
		t.Fatalf("failing items after a restart = %v", got)
	}
	if err := newProcess.ItemsFailing(ctx, "mail-outbox", processTwoMail, 0); err != nil || len(failing(processTwoMail)) != 0 {
		t.Fatalf("failing items after the repair = %v, %v", failing(processTwoMail), err)
	}
	ready, err = newProcess.RequiredWorkersReady(ctx)
	if err != nil || !ready {
		t.Fatalf("new process expected workers readiness = %v, %v", ready, err)
	}
	newProcess.now = func() time.Time { return now.Add(2 * time.Minute) }
	ready, err = newProcess.RequiredWorkersReady(ctx)
	if err != nil || ready {
		t.Fatalf("stale expected worker readiness = %v, %v; want false, nil", ready, err)
	}
	if err := gormDB.Where("instance_key IN ?", []string{processOneMaintenance, processOneMail, processTwoMaintenance, processTwoMail}).Delete(&models.WorkerInstance{}).Error; err != nil {
		t.Fatalf("delete expected-worker fixtures: %v", err)
	}
}

func workerByName(workers []WorkerView, name string) (WorkerView, int) {
	var match WorkerView
	count := 0
	for _, worker := range workers {
		if worker.Name == name {
			match = worker
			count++
		}
	}
	return match, count
}
