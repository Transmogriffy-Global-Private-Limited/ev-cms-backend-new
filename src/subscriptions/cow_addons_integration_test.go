package subscriptions

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/google/uuid"
)

// Uses the project's existing TEST_DATABASE_URL-gated disposable PG fixture.
// It MUST NOT be run against a populated development or production database.
func TestCowCommercialFoundationPostgres(t *testing.T) {
	database := repairTestDatabase(t)
	now := time.Now().UTC()
	principal := repairTestActor(t, database, now)
	cpo := repairTestCPO(t, database, now)
	ctx := context.Background()
	svc := NewService(database, nil)
	plan, err := svc.CreatePlan(ctx, principal, CreatePlanRequest{Code: "cow_c1_" + uuid.NewString()[:8], Name: "CoW Foundation Test", Terms: PlanTermsInput{Currency: "INR", PriceMinor: 12000, BillingInterval: "MONTHLY", IntervalCount: 1}})
	if err != nil || plan.Draft == nil {
		t.Fatalf("create draft: %+v %v", plan, err)
	}
	initial, err := svc.GetPlanCowAddons(ctx, principal, plan.Plan.ID)
	if err != nil || len(initial.Offerings) != 1 || initial.Offerings[0].Mode != "NOT_OFFERED" || initial.Offerings[0].Version != 0 {
		t.Fatalf("legacy default offer: %+v %v", initial, err)
	}
	v0, v1 := int64(0), int64(1)
	set, err := svc.SetDraftCowOffering(ctx, principal, plan.Plan.ID, CowAddonChange{Mode: "INCLUDED", ExpectedVersion: &v0, Reason: "Manual inclusion for plan"})
	if err != nil || set.Mode != "INCLUDED" || set.Version != 1 {
		t.Fatalf("set draft: %+v %v", set, err)
	}
	same, err := svc.SetDraftCowOffering(ctx, principal, plan.Plan.ID, CowAddonChange{Mode: "INCLUDED", ExpectedVersion: &v1, Reason: "Repeat same intended state"})
	if err != nil || same.Version != 1 {
		t.Fatalf("idempotent no-op: %+v %v", same, err)
	}
	if _, err := svc.SetDraftCowOffering(ctx, principal, plan.Plan.ID, CowAddonChange{Mode: "NOT_OFFERED", ExpectedVersion: &v0, Reason: "Stale admin state"}); err == nil {
		t.Fatal("stale offering update succeeded")
	}
	published, err := svc.PublishPlan(ctx, principal, plan.Plan.ID)
	if err != nil || len(published.Published) != 1 {
		t.Fatalf("publish: %+v %v", published, err)
	}
	if err := database.Model(&cowPlanAddonRow{}).Where("plan_version_id=?", set.PlanVersionID).
		Updates(map[string]any{"reason": "Attempted immutable mutation", "version": 2}).Error; err == nil {
		t.Fatal("published offering modified directly")
	}
	noOffering, err := svc.CreatePlan(ctx, principal, CreatePlanRequest{Code: "cow_c1_blank_" + uuid.NewString()[:8], Name: "No Offering", Terms: PlanTermsInput{Currency: "INR", PriceMinor: 12000, BillingInterval: "MONTHLY", IntervalCount: 1}})
	if err != nil {
		t.Fatal(err)
	}
	noOffering, err = svc.PublishPlan(ctx, principal, noOffering.Plan.ID)
	if err != nil || len(noOffering.Published) != 1 {
		t.Fatal(err)
	}
	if err := database.Create(&cowPlanAddonRow{PlanVersionID: noOffering.Published[0].ID,
		Mode: "PAID_ADDON", PriceMinor: 1, Version: 1, ChangedBy: principal.UserID,
		Reason: "Illegal post-publish insert", ChangedAt: now, CreatedAt: now}).Error; err == nil {
		t.Fatal("inserting missing CoW child after plan publication was accepted")
	}
	issued, err := svc.Issue(ctx, principal, cpo.ID, IssueRequest{PlanVersionID: published.Published[0].ID, Reason: "Initial existing parent", IdempotencyKey: "cow-c1-issue-" + uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	view, err := svc.GetSubscriptionCowAddon(ctx, principal, cpo.ID)
	if err != nil || view.Proposal != nil || view.PlanOffering.Mode != "INCLUDED" || view.CommercialEnforcement {
		t.Fatalf("initial shadow view: %+v %v", view, err)
	}
	proposal, err := svc.SetSubscriptionCowProposal(ctx, principal, cpo.ID, CowAddonChange{Mode: "PAID_ADDON", PriceMinor: 2500, ExpectedVersion: &v0, Reason: "CPO requested an addon"})
	if err != nil || proposal.Proposal == nil || proposal.Proposal.Version != 1 || proposal.SubscriptionID != issued.Subscription.ID {
		t.Fatalf("attach proposal: %+v %v", proposal, err)
	}
	sameProposal, err := svc.SetSubscriptionCowProposal(ctx, principal, cpo.ID, CowAddonChange{Mode: "PAID_ADDON", PriceMinor: 2500, ExpectedVersion: &v1, Reason: "Same proposal again"})
	if err != nil || sameProposal.Proposal == nil || sameProposal.Proposal.Version != 1 {
		t.Fatalf("proposal no-op: %+v %v", sameProposal, err)
	}
	if _, err := svc.SetSubscriptionCowProposal(ctx, principal, cpo.ID, CowAddonChange{Mode: "INCLUDED", ExpectedVersion: &v0, Reason: "Stale proposal attempt"}); err == nil {
		t.Fatal("stale proposal accepted")
	}
	other := repairTestCPO(t, database, now)
	if _, err := svc.GetSubscriptionCowAddon(ctx, principal, other.ID); err == nil {
		t.Fatal("CPO without parent was given an addon")
	}
	if _, err := svc.SetSubscriptionCowProposal(ctx, principal, other.ID, CowAddonChange{Mode: "INCLUDED", ExpectedVersion: &v0, Reason: "Foreign parent attempt"}); err == nil {
		t.Fatal("foreign/no-parent proposal accepted")
	}
	if err := database.Model(&cowSubscriptionProposalRow{}).Where("id=?", proposal.Proposal.ID).Update("period_sequence", int64(999)).Error; err == nil {
		t.Fatal("proposal period changed by direct SQL")
	}
	if _, err := svc.Renew(ctx, principal, cpo.ID, RenewRequest{Reason: "Manual base subscription renewal", IdempotencyKey: "cow-c1-renew-" + uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	after, err := svc.GetSubscriptionCowAddon(ctx, principal, cpo.ID)
	if err != nil || after.PeriodSequence != proposal.PeriodSequence+1 || after.Proposal != nil {
		t.Fatalf("new period should not auto-attach old proposal: %+v %v", after, err)
	}
	var historical int64
	if err := database.Model(&cowSubscriptionProposalRow{}).Where("subscription_id=? AND period_sequence=?", issued.Subscription.ID, proposal.PeriodSequence).Count(&historical).Error; err != nil || historical != 1 {
		t.Fatalf("historical proposal missing: %d %v", historical, err)
	}
	if err := database.Model(&cowSubscriptionProposalRow{}).Where("id=?", proposal.Proposal.ID).Update("price_minor", int64(2700)).Error; err == nil {
		t.Fatal("historical proposal updated after renewal")
	}
	var count int64
	if err := database.Table("cow_subscription_addon_proposal_events").Where("proposal_id=?", proposal.Proposal.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("expected exactly one proposal event: %d %v", count, err)
	}
	var row cowSubscriptionProposalRow
	if err := database.First(&row, "id=?", proposal.Proposal.ID).Error; err != nil || row.Version != 1 || row.PriceMinor != 2500 {
		t.Fatalf("historical row corrupted: %+v %v", row, err)
	}
}

// Two simultaneous first proposals must serialize on the same parent and
// cannot both win revision zero or leave duplicated audit/event history.
func TestCowCommercialProposalCASConcurrencyPostgres(t *testing.T) {
	database := repairTestDatabase(t)
	now := time.Now().UTC()
	principal := repairTestActor(t, database, now)
	cpo := repairTestCPO(t, database, now)
	ctx := context.Background()
	svc := NewService(database, nil)
	versionID := repairTestPlan(t, svc, principal)
	issued, err := svc.Issue(ctx, principal, cpo.ID, IssueRequest{
		PlanVersionID: versionID, Reason: "Prepare concurrent proposal fixture", IdempotencyKey: "cow-c1-race-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	type result struct{ err error }
	out := make(chan result, 2)
	var wg sync.WaitGroup
	for _, mode := range []string{"INCLUDED", "PAID_ADDON"} {
		mode := mode
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			v := int64(0)
			price := int64(0)
			if mode == "PAID_ADDON" {
				price = 500
			}
			_, e := svc.SetSubscriptionCowProposal(ctx, principal, cpo.ID, CowAddonChange{
				Mode: mode, PriceMinor: price, ExpectedVersion: &v, Reason: "Competing first attachment",
			})
			out <- result{err: e}
		}()
	}
	close(start)
	wg.Wait()
	close(out)
	succeeded, refused := 0, 0
	for res := range out {
		if res.err == nil {
			succeeded++
		} else if api, ok := res.err.(*auth.APIError); ok && api.Status == 409 {
			refused++
		} else {
			t.Fatalf("unexpected race error: %v", res.err)
		}
	}
	if succeeded != 1 || refused != 1 {
		t.Fatalf("race results accepted=%d conflict=%d; want 1/1", succeeded, refused)
	}
	var records int64
	if err := database.Model(&cowSubscriptionProposalRow{}).Where("subscription_id = ?", issued.Subscription.ID).Count(&records).Error; err != nil || records != 1 {
		t.Fatalf("proposals after race %d err=%v", records, err)
	}
	var events int64
	if err := database.Table("cow_subscription_addon_proposal_events").
		Joins("JOIN cow_subscription_addon_proposals p ON p.id = cow_subscription_addon_proposal_events.proposal_id").
		Where("p.subscription_id = ?", issued.Subscription.ID).Count(&events).Error; err != nil || events != 1 {
		t.Fatalf("events after race %d err=%v", events, err)
	}
}
