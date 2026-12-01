package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// C1 is deliberately non-authorizing. Neither these commercial proposals nor
// plan offerings grant CoW access or change Run 1's manually enabled module.
type CowAddonChange struct {
	Mode            string `json:"mode"`
	PriceMinor      int64  `json:"price_minor"`
	ExpectedVersion *int64 `json:"expected_version"`
	Reason          string `json:"reason"`
}

type CowPlanAddonView struct {
	PlanVersionID uuid.UUID  `json:"plan_version_id"`
	PlanVersion   int        `json:"plan_version"`
	PlanStatus    string     `json:"plan_status"`
	Mode          string     `json:"mode"`
	PriceMinor    int64      `json:"price_minor"`
	Currency      string     `json:"currency"`
	Version       int64      `json:"version"`
	ChangedAt     *time.Time `json:"changed_at,omitempty"`
}

type CowPlanAddonsView struct {
	PlanID    uuid.UUID          `json:"plan_id"`
	Offerings []CowPlanAddonView `json:"offerings"`
}

type CowSubscriptionProposalView struct {
	ID         uuid.UUID `json:"id"`
	Mode       string    `json:"mode"`
	PriceMinor int64     `json:"price_minor"`
	Currency   string    `json:"currency"`
	Version    int64     `json:"version"`
}

type CowSubscriptionAddonView struct {
	CPOID                 uuid.UUID                    `json:"cpo_id"`
	SubscriptionID        uuid.UUID                    `json:"subscription_id"`
	PlanVersionID         uuid.UUID                    `json:"plan_version_id"`
	PeriodSequence        int64                        `json:"period_sequence"`
	PeriodStartsAt        time.Time                    `json:"period_starts_at"`
	PeriodEndsAt          time.Time                    `json:"period_ends_at"`
	SubscriptionStatus    string                       `json:"subscription_status"`
	PlanOffering          CowPlanAddonView             `json:"plan_offering"`
	Proposal              *CowSubscriptionProposalView `json:"proposal,omitempty"`
	CommercialEnforcement bool                         `json:"commercial_enforcement"`
}

type cowPlanAddonRow struct {
	PlanVersionID uuid.UUID `gorm:"column:plan_version_id;primaryKey"`
	Mode          string    `gorm:"column:mode"`
	PriceMinor    int64     `gorm:"column:price_minor"`
	Version       int64     `gorm:"column:version"`
	ChangedBy     uuid.UUID `gorm:"column:changed_by_user_id"`
	Reason        string    `gorm:"column:reason"`
	ChangedAt     time.Time `gorm:"column:changed_at"`
	CreatedAt     time.Time `gorm:"column:created_at"`
}

func (cowPlanAddonRow) TableName() string { return "cow_plan_addon_offerings" }

type cowSubscriptionProposalRow struct {
	ID             uuid.UUID `gorm:"column:id;primaryKey"`
	CPOID          uuid.UUID `gorm:"column:cpo_id"`
	SubscriptionID uuid.UUID `gorm:"column:subscription_id"`
	PeriodSequence int64     `gorm:"column:period_sequence"`
	PlanVersionID  uuid.UUID `gorm:"column:plan_version_id"`
	Mode           string    `gorm:"column:mode"`
	PriceMinor     int64     `gorm:"column:price_minor"`
	Version        int64     `gorm:"column:version"`
	ChangedBy      uuid.UUID `gorm:"column:changed_by_user_id"`
	Reason         string    `gorm:"column:reason"`
	ChangedAt      time.Time `gorm:"column:changed_at"`
	CreatedAt      time.Time `gorm:"column:created_at"`
}

func (cowSubscriptionProposalRow) TableName() string { return "cow_subscription_addon_proposals" }

func validateCowAddonChange(change CowAddonChange) error {
	if change.ExpectedVersion == nil || *change.ExpectedVersion < 0 {
		return invalid("expected_version", "A nonnegative expected_version is required.")
	}
	if change.Mode != "NOT_OFFERED" && change.Mode != "INCLUDED" && change.Mode != "PAID_ADDON" {
		return invalid("mode", "mode must be NOT_OFFERED, INCLUDED, or PAID_ADDON.")
	}
	if (change.Mode == "PAID_ADDON" && change.PriceMinor <= 0) || (change.Mode != "PAID_ADDON" && change.PriceMinor != 0) {
		return invalid("price_minor", "PAID_ADDON needs a positive minor-unit amount; all other modes need zero.")
	}
	if n := len(strings.TrimSpace(change.Reason)); n < 3 || n > 500 {
		return invalid("reason", "reason must contain 3-500 UTF-8 bytes after trimming.")
	}
	return nil
}

func cowPlanOfferingView(v models.SubscriptionPlanVersion, row cowPlanAddonRow) CowPlanAddonView {
	out := CowPlanAddonView{PlanVersionID: v.ID, PlanVersion: v.Version, PlanStatus: v.Status,
		Mode: "NOT_OFFERED", Currency: v.Currency}
	if row.Version > 0 {
		when := row.ChangedAt
		out.Mode, out.PriceMinor, out.Version, out.ChangedAt = row.Mode, row.PriceMinor, row.Version, &when
	}
	return out
}

func readCowOffering(tx *gorm.DB, version uuid.UUID) (cowPlanAddonRow, error) {
	var row cowPlanAddonRow
	err := tx.Where("plan_version_id = ?", version).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cowPlanAddonRow{}, nil
	}
	return row, err
}

// GetPlanCowAddons is an additive SuperAdmin read. Historic published versions
// are shown as stored, rather than retroactively reinterpreting their terms.
func (service *Service) GetPlanCowAddons(ctx context.Context, principal auth.Principal, planID uuid.UUID) (CowPlanAddonsView, error) {
	if err := requirePlatform(principal); err != nil {
		return CowPlanAddonsView{}, err
	}
	var plan models.SubscriptionPlan
	if err := service.database.WithContext(ctx).First(&plan, "id = ?", planID).Error; err != nil {
		return CowPlanAddonsView{}, notFound("subscription_plan_not_found", "Subscription plan was not found.", err)
	}
	var versions []models.SubscriptionPlanVersion
	if err := service.database.WithContext(ctx).Where("plan_id = ?", planID).Order("version DESC").Find(&versions).Error; err != nil {
		return CowPlanAddonsView{}, err
	}
	out := CowPlanAddonsView{PlanID: planID, Offerings: make([]CowPlanAddonView, 0, len(versions))}
	for _, version := range versions {
		row, err := readCowOffering(service.database.WithContext(ctx), version.ID)
		if err != nil {
			return CowPlanAddonsView{}, err
		}
		out.Offerings = append(out.Offerings, cowPlanOfferingView(version, row))
	}
	return out, nil
}

// SetDraftCowOffering locks the parent plan, serializing publication with edits.
// PostgreSQL separately rejects all modifications of a published offering.
func (service *Service) SetDraftCowOffering(ctx context.Context, principal auth.Principal, planID uuid.UUID, change CowAddonChange) (CowPlanAddonView, error) {
	if err := requirePlatform(principal); err != nil {
		return CowPlanAddonView{}, err
	}
	if err := validateCowAddonChange(change); err != nil {
		return CowPlanAddonView{}, err
	}
	var view CowPlanAddonView
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var plan models.SubscriptionPlan
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&plan, "id = ?", planID).Error; err != nil {
			return notFound("subscription_plan_not_found", "Subscription plan was not found.", err)
		}
		if plan.Status == "ARCHIVED" {
			return conflict("subscription_plan_archived", "Archived plans cannot be edited.")
		}
		var version models.SubscriptionPlanVersion
		if err := tx.Where("plan_id = ? AND status = 'DRAFT'", planID).Take(&version).Error; err != nil {
			return notFound("subscription_plan_draft_not_found", "A draft version is required before editing CoW offerings.", err)
		}
		before, err := readCowOffering(tx, version.ID)
		if err != nil {
			return err
		}
		if before.Version != *change.ExpectedVersion {
			return conflict("cow_addon_version_conflict", "The CoW offering changed; read it again.")
		}
		view = cowPlanOfferingView(version, before)
		if before.Version == math.MaxInt64 {
			return conflict("cow_addon_version_exhausted", "CoW offering version has reached its limit.")
		}
		if view.Mode == change.Mode && view.PriceMinor == change.PriceMinor {
			return nil
		}
		now := service.now()
		row := cowPlanAddonRow{PlanVersionID: version.ID, Mode: change.Mode, PriceMinor: change.PriceMinor,
			Version: before.Version + 1, ChangedBy: principal.UserID, Reason: strings.TrimSpace(change.Reason), ChangedAt: now}
		if before.Version == 0 {
			row.CreatedAt = now
			if err := tx.Create(&row).Error; err != nil {
				return mapWriteError(err, "cow_addon_conflict")
			}
		} else {
			result := tx.Model(&cowPlanAddonRow{}).Where("plan_version_id=? AND version=?", version.ID, before.Version).
				Updates(map[string]any{"mode": row.Mode, "price_minor": row.PriceMinor, "version": row.Version,
					"changed_by_user_id": row.ChangedBy, "reason": row.Reason, "changed_at": now})
			if result.Error != nil {
				return mapWriteError(result.Error, "cow_addon_conflict")
			}
			if result.RowsAffected != 1 {
				return conflict("cow_addon_version_conflict", "The CoW offering changed; read it again.")
			}
		}
		if err := tx.Exec(`INSERT INTO cow_plan_addon_offering_events
			(id,plan_version_id,version,old_mode,new_mode,old_price_minor,new_price_minor,actor_user_id,reason,occurred_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, uuid.New(), version.ID, row.Version, view.Mode, row.Mode,
			view.PriceMinor, row.PriceMinor, principal.UserID, row.Reason, now).Error; err != nil {
			return fmt.Errorf("record CoW plan offering event: %w", err)
		}
		if err := writeAudit(tx, principal.UserID, "COW_PLAN_ADDON_OFFERING_CHANGED", "SUBSCRIPTION_PLAN", planID,
			models.JSONB{"plan_version_id": version.ID, "mode": row.Mode, "version": row.Version}, now); err != nil {
			return err
		}
		if err := service.emit(tx, principal.UserID, "platform.cow.plan_offering_changed", "SUBSCRIPTION_PLAN", planID.String(),
			models.JSONB{"plan_version_id": version.ID, "mode": row.Mode, "version": row.Version}); err != nil {
			return err
		}
		view = cowPlanOfferingView(version, row)
		return nil
	})
	if err != nil {
		return CowPlanAddonView{}, err
	}
	return view, nil
}

func (service *Service) readCurrentCowSubscription(tx *gorm.DB, cpoID uuid.UUID, forUpdate bool) (models.CPOSubscription, error) {
	var sub models.CPOSubscription
	q := tx.Where("cpo_id = ? AND status IN ?", cpoID, currentStatuses).
		Order("current_period_ends_at DESC, updated_at DESC, id DESC")
	if forUpdate {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Take(&sub).Error; err != nil {
		return sub, notFound("subscription_not_found", "A current parent subscription is required for a CoW proposal.", err)
	}
	return sub, nil
}

func cowProposalView(row cowSubscriptionProposalRow, currency string) *CowSubscriptionProposalView {
	if row.Version == 0 {
		return nil
	}
	return &CowSubscriptionProposalView{ID: row.ID, Mode: row.Mode, PriceMinor: row.PriceMinor,
		Currency: currency, Version: row.Version}
}

func readCowProposal(tx *gorm.DB, subscriptionID uuid.UUID, sequence int64) (cowSubscriptionProposalRow, error) {
	var row cowSubscriptionProposalRow
	err := tx.Where("subscription_id = ? AND period_sequence = ?", subscriptionID, sequence).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cowSubscriptionProposalRow{}, nil
	}
	return row, err
}

func cowSubscriptionAddonView(tx *gorm.DB, sub models.CPOSubscription) (CowSubscriptionAddonView, error) {
	var version models.SubscriptionPlanVersion
	if err := tx.First(&version, "id = ?", sub.PlanVersionID).Error; err != nil {
		return CowSubscriptionAddonView{}, err
	}
	planRow, err := readCowOffering(tx, version.ID)
	if err != nil {
		return CowSubscriptionAddonView{}, err
	}
	proposal, err := readCowProposal(tx, sub.ID, sub.CurrentPeriodSequence)
	if err != nil {
		return CowSubscriptionAddonView{}, err
	}
	return CowSubscriptionAddonView{CPOID: sub.CPOID, SubscriptionID: sub.ID, PlanVersionID: version.ID,
		PeriodSequence: sub.CurrentPeriodSequence, PeriodStartsAt: sub.CurrentPeriodStartsAt,
		PeriodEndsAt: sub.CurrentPeriodEndsAt, SubscriptionStatus: sub.Status,
		PlanOffering: cowPlanOfferingView(version, planRow), Proposal: cowProposalView(proposal, version.Currency),
		CommercialEnforcement: false}, nil
}

func (service *Service) GetSubscriptionCowAddon(ctx context.Context, principal auth.Principal, cpoID uuid.UUID) (CowSubscriptionAddonView, error) {
	if err := requirePlatform(principal); err != nil {
		return CowSubscriptionAddonView{}, err
	}
	tx := service.database.WithContext(ctx)
	sub, err := service.readCurrentCowSubscription(tx, cpoID, false)
	if err != nil {
		return CowSubscriptionAddonView{}, err
	}
	return cowSubscriptionAddonView(tx, sub)
}

// SetSubscriptionCowProposal attaches an *unauthorized* proposed add-on to the
// current period of an existing subscription, never a second subscription.
// Parent row locking prevents writing a proposal against a concurrently
// renewed or switched plan. No proposal is payment proof or CoW permission.
func (service *Service) SetSubscriptionCowProposal(ctx context.Context, principal auth.Principal, cpoID uuid.UUID, change CowAddonChange) (CowSubscriptionAddonView, error) {
	if err := requirePlatform(principal); err != nil {
		return CowSubscriptionAddonView{}, err
	}
	if err := validateCowAddonChange(change); err != nil {
		return CowSubscriptionAddonView{}, err
	}
	var out CowSubscriptionAddonView
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		sub, err := service.readCurrentCowSubscription(tx, cpoID, true)
		if err != nil {
			return err
		}
		before, err := readCowProposal(tx, sub.ID, sub.CurrentPeriodSequence)
		if err != nil {
			return err
		}
		if before.Version != *change.ExpectedVersion {
			return conflict("cow_addon_version_conflict", "The CoW subscription proposal changed; read it again.")
		}
		if before.Version == math.MaxInt64 {
			return conflict("cow_addon_version_exhausted", "CoW proposal version has reached its limit.")
		}
		if before.Version != 0 && before.Mode == change.Mode && before.PriceMinor == change.PriceMinor {
			out, err = cowSubscriptionAddonView(tx, sub)
			return err
		}
		if before.Version == 0 && change.Mode == "NOT_OFFERED" {
			out, err = cowSubscriptionAddonView(tx, sub)
			return err
		}
		now := service.now()
		row := cowSubscriptionProposalRow{ID: before.ID, CPOID: cpoID, SubscriptionID: sub.ID,
			PeriodSequence: sub.CurrentPeriodSequence, PlanVersionID: sub.PlanVersionID,
			Mode: change.Mode, PriceMinor: change.PriceMinor, Version: before.Version + 1,
			ChangedBy: principal.UserID, Reason: strings.TrimSpace(change.Reason), ChangedAt: now}
		if before.Version == 0 {
			row.ID, row.CreatedAt = uuid.New(), now
			if err := tx.Create(&row).Error; err != nil {
				return mapWriteError(err, "cow_addon_conflict")
			}
		} else {
			result := tx.Model(&cowSubscriptionProposalRow{}).Where("id=? AND version=?", before.ID, before.Version).
				Updates(map[string]any{"mode": row.Mode, "price_minor": row.PriceMinor, "version": row.Version,
					"changed_by_user_id": row.ChangedBy, "reason": row.Reason, "changed_at": now})
			if result.Error != nil {
				return mapWriteError(result.Error, "cow_addon_conflict")
			}
			if result.RowsAffected != 1 {
				return conflict("cow_addon_version_conflict", "The CoW proposal changed; read it again.")
			}
		}
		oldMode, oldPrice := "NOT_OFFERED", int64(0)
		if before.Version > 0 {
			oldMode, oldPrice = before.Mode, before.PriceMinor
		}
		if err := tx.Exec(`INSERT INTO cow_subscription_addon_proposal_events
			(id,proposal_id,version,old_mode,new_mode,old_price_minor,new_price_minor,actor_user_id,reason,occurred_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, uuid.New(), row.ID, row.Version, oldMode, row.Mode,
			oldPrice, row.PriceMinor, principal.UserID, row.Reason, now).Error; err != nil {
			return fmt.Errorf("record CoW subscription proposal event: %w", err)
		}
		if err := writeAudit(tx, principal.UserID, "COW_SUBSCRIPTION_ADDON_PROPOSED", "CPO_SUBSCRIPTION", sub.ID,
			models.JSONB{"cpo_id": cpoID, "period_sequence": sub.CurrentPeriodSequence, "mode": row.Mode, "version": row.Version}, now); err != nil {
			return err
		}
		if err := service.emit(tx, principal.UserID, "platform.cow.subscription_addon_proposed", "CPO_SUBSCRIPTION", sub.ID.String(),
			models.JSONB{"cpo_id": cpoID, "period_sequence": sub.CurrentPeriodSequence, "mode": row.Mode, "version": row.Version}); err != nil {
			return err
		}
		out, err = cowSubscriptionAddonView(tx, sub)
		return err
	})
	if err != nil {
		return CowSubscriptionAddonView{}, err
	}
	return out, nil
}
