package homecpo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/subscriptions"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	permanentPlanCode  = "home_cpo_permanent"
	permanentPlanYears = 120
	// A period with at least this long left counts as permanent and is not
	// touched, so ordinary restarts change nothing for the next 70 years.
	permanentRemainingYears = 50
)

// ensurePermanentSubscription gives the CPO the free 120-year plan when it has
// no current subscription or one that will run out. Subscription rules have no
// "never ends", so this uses the longest period they allow. A subscription
// paused or marked past due by hand keeps that status; neither blocks charging.
func ensurePermanentSubscription(ctx context.Context, tx *gorm.DB, service *subscriptions.Service, principal auth.Principal, cpoID uuid.UUID, now time.Time) (bool, error) {
	key := func() string { return "home-cpo-seed:" + uuid.NewString() }
	current, err := service.GetCurrent(ctx, principal, cpoID)
	var apiErr *auth.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
		versionID, err := permanentPlanVersion(ctx, tx, service, principal)
		if err != nil {
			return false, err
		}
		if _, err := service.Issue(ctx, principal, cpoID, subscriptions.IssueRequest{
			PlanVersionID: versionID, Reason: seedReason, IdempotencyKey: key(),
		}); err != nil {
			return false, fmt.Errorf("issue permanent subscription: %w", err)
		}
		return true, nil
	case err != nil:
		return false, fmt.Errorf("read current subscription: %w", err)
	}

	changed := false
	if current.Subscription.CurrentPeriodEndsAt.Before(now.AddDate(permanentRemainingYears, 0, 0)) {
		versionID, err := permanentPlanVersion(ctx, tx, service, principal)
		if err != nil {
			return false, err
		}
		if _, err := service.ChangePlan(ctx, principal, cpoID, subscriptions.ChangePlanRequest{
			PlanVersionID: versionID, Reason: seedReason, IdempotencyKey: key(),
		}); err != nil {
			return false, fmt.Errorf("move to permanent subscription: %w", err)
		}
		changed = true
	}
	if current.Subscription.Status == "TRIAL" {
		if _, err := service.Activate(ctx, principal, cpoID, subscriptions.TransitionRequest{
			Reason: seedReason, IdempotencyKey: key(),
		}); err != nil {
			return false, fmt.Errorf("activate permanent subscription: %w", err)
		}
		changed = true
	}
	return changed, nil
}

// permanentPlanVersion finds the published permanent plan or creates it through
// the normal draft, module offering, publish steps. A plan that was archived or
// republished with other terms is left alone and a new one gets the next code.
func permanentPlanVersion(ctx context.Context, tx *gorm.DB, service *subscriptions.Service, principal auth.Principal) (uuid.UUID, error) {
	var found []uuid.UUID
	if err := tx.WithContext(ctx).Raw(`
		SELECT version.id
		  FROM subscription_plan_versions version
		  JOIN subscription_plans plan ON plan.id = version.plan_id
		  JOIN cow_plan_addon_offerings offering ON offering.plan_version_id = version.id
		 WHERE (plan.code = ? OR plan.code ~ ?)
		   AND plan.status = 'PUBLISHED' AND version.status = 'PUBLISHED'
		   AND version.price_minor = 0 AND version.trial_days = 0
		   AND version.billing_interval = 'YEARLY' AND version.interval_count = ?
		   AND offering.mode = 'INCLUDED'
		 ORDER BY plan.created_at, version.version DESC
		 LIMIT 1`, permanentPlanCode, "^"+permanentPlanCode+"_[0-9]+$", permanentPlanYears).Scan(&found).Error; err != nil {
		return uuid.Nil, fmt.Errorf("find permanent plan: %w", err)
	}
	if len(found) == 1 {
		return found[0], nil
	}

	code := permanentPlanCode
	for next := 2; ; next++ {
		var taken bool
		if err := tx.WithContext(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM subscription_plans WHERE code = ?)`, code).Scan(&taken).Error; err != nil {
			return uuid.Nil, fmt.Errorf("choose permanent plan code: %w", err)
		}
		if !taken {
			break
		}
		code = fmt.Sprintf("%s_%d", permanentPlanCode, next)
	}
	plan, err := service.CreatePlan(ctx, principal, subscriptions.CreatePlanRequest{
		Code: code, Name: "Home company (permanent)",
		Description: "Free 120-year plan with every module, for the platform owner's own company. Created at startup; do not issue it to other CPOs.",
		Terms: subscriptions.PlanTermsInput{
			Currency: "INR", PriceMinor: 0, BillingInterval: "YEARLY", IntervalCount: permanentPlanYears,
		},
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("create permanent plan: %w", err)
	}
	firstVersion := int64(0)
	if _, err := service.SetDraftCowOffering(ctx, principal, plan.Plan.ID, subscriptions.CowAddonChange{
		Mode: "INCLUDED", ExpectedVersion: &firstVersion, Reason: seedReason,
	}); err != nil {
		return uuid.Nil, fmt.Errorf("include CoW in permanent plan: %w", err)
	}
	published, err := service.PublishPlan(ctx, principal, plan.Plan.ID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("publish permanent plan: %w", err)
	}
	if len(published.Published) != 1 {
		return uuid.Nil, errors.New("permanent plan has no published version")
	}
	return published.Published[0].ID, nil
}
