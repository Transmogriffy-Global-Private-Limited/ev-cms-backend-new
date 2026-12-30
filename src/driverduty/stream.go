package driverduty

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// DriverFeed is what the Driver live stream reads.
type DriverFeed interface {
	ListDriver(ctx context.Context, cpoID, driverID uuid.UUID, after int64, limit int, eventTypes []string) (operationalrealtime.Page, error)
	LatestDriverEventID(ctx context.Context, cpoID, driverID uuid.UUID) (int64, error)
	StreamTiming() (time.Duration, time.Duration, int)
}

// MutedTopics lists the topics whose pop-ups a Driver has silenced.
type MutedTopics func(ctx context.Context, cpoID, driverID uuid.UUID) (map[notify.Topic]bool, error)

var errEventQuery = apiError(http.StatusBadRequest, "invalid_event_query", "The event cursor is invalid.")

// RegisterDriverStream mounts GET /realtime/stream on the Driver group
// (normally /api/v1/driver): the Driver's own messages as SSE. Strict Driver
// session and matching X-CPO-App-ID, like every Driver work route.
func RegisterDriverStream(group *gin.RouterGroup, authService *driverauth.Service, feed DriverFeed, mutedTopics MutedTopics) {
	group.GET("/realtime/stream", noStore, authService.Authenticate(), driverauth.RequireAppID(), func(ctx *gin.Context) {
		streamDriver(ctx, feed, mutedTopics, func(c context.Context, token string) (driverauth.Principal, error) {
			return authService.ValidateAccess(c, token)
		})
	})
}

func streamDriver(ctx *gin.Context, feed DriverFeed, mutedTopics MutedTopics, validate func(context.Context, string) (driverauth.Principal, error)) {
	principal, ok := driverauth.CurrentPrincipal(ctx)
	if !ok {
		writeError(ctx, errForbidden)
		return
	}
	parts := strings.Fields(strings.TrimSpace(ctx.GetHeader("Authorization")))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		writeError(ctx, errForbidden)
		return
	}
	request := ctx.Request.Context()
	// No cursor: start from now. The app reads GET /work and GET /unit on
	// connect; old reminders are not replayed.
	raw := ctx.Query("after_id")
	if strings.TrimSpace(raw) == "" {
		raw = ctx.GetHeader("Last-Event-ID")
	}
	var cursor int64
	if strings.TrimSpace(raw) == "" {
		latest, err := feed.LatestDriverEventID(request, principal.CPOID, principal.DriverID)
		if err != nil {
			writeError(ctx, err)
			return
		}
		cursor = latest
	} else {
		after, _, err := operationalrealtime.ParseCursor(raw, "")
		if err != nil {
			writeError(ctx, errEventQuery)
			return
		}
		cursor = after
	}
	muted := func() (map[notify.Topic]bool, error) {
		return mutedTopics(request, principal.CPOID, principal.DriverID)
	}
	types := notify.DriverTypes()
	poll, heartbeat, batch := feed.StreamTiming()
	page, err := feed.ListDriver(request, principal.CPOID, principal.DriverID, cursor, batch, types)
	if err != nil {
		writeError(ctx, err)
		return
	}
	ctx.Header("Content-Type", "text/event-stream")
	ctx.Header("Cache-Control", "no-cache, no-store")
	ctx.Header("Connection", "keep-alive")
	ctx.Header("X-Accel-Buffering", "no")
	_ = http.NewResponseController(ctx.Writer).SetWriteDeadline(time.Time{})
	ctx.Status(http.StatusOK)
	if err := notify.WriteSSEWithPush(ctx.Writer, page.Events, muted); err != nil {
		return
	}
	cursor = page.NextCursor
	ctx.Writer.Flush()
	// drain sends every waiting record; false means the client is gone.
	drain := func() bool {
		for {
			next, err := feed.ListDriver(request, principal.CPOID, principal.DriverID, cursor, batch, types)
			if err != nil || len(next.Events) == 0 {
				return err == nil || request.Err() == nil
			}
			if err := notify.WriteSSEWithPush(ctx.Writer, next.Events, muted); err != nil {
				return false
			}
			cursor = next.NextCursor
			ctx.Writer.Flush()
			if !next.HasMore {
				return true
			}
		}
	}
	pollTicker, heartbeatTicker := time.NewTicker(poll), time.NewTicker(heartbeat)
	defer pollTicker.Stop()
	defer heartbeatTicker.Stop()
	for {
		select {
		case <-request.Done():
			return
		case <-pollTicker.C:
			if !drain() {
				return
			}
		case <-heartbeatTicker.C:
			refreshed, err := validate(request, parts[1])
			if err != nil || refreshed.DriverID != principal.DriverID || refreshed.CPOID != principal.CPOID ||
				refreshed.SessionID != principal.SessionID || refreshed.CPOAppID != principal.CPOAppID {
				// Send what is waiting (a suspension, a shift ended because
				// CoW was turned off) before closing.
				drain()
				return
			}
			if _, err := fmt.Fprintf(ctx.Writer, ": heartbeat %s\n\n", time.Now().UTC().Format(time.RFC3339)); err != nil {
				return
			}
			ctx.Writer.Flush()
		}
	}
}
