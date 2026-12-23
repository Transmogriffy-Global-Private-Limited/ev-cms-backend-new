package homecpo

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/subscriptions"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Outcome says what one start did.
type Outcome string

const (
	OutcomeOff         Outcome = "OFF"          // the switch is off
	OutcomeCreated     Outcome = "CREATED"      // no CPOs existed; company created
	OutcomeFilled      Outcome = "FILLED"       // company found; something missing was added
	OutcomeComplete    Outcome = "COMPLETE"     // company found; nothing was missing
	OutcomeNoMatch     Outcome = "NO_MATCH"     // other CPOs exist, none with this GSTIN
	OutcomeMailOff     Outcome = "MAIL_OFF"     // the admin's invitation could not be sent
	OutcomeNoAdmin     Outcome = "NO_ADMIN"     // no active SuperAdmin to record the work against
	OutcomeNotRepaired Outcome = "NOT_REPAIRED" // company found; adding the missing parts failed
)

// Dependencies are the already configured parts startup shares with the seed.
type Dependencies struct {
	Outbox      *cmsmail.Outbox
	MailEnabled bool
	Events      *platformops.Service
	Frontend    config.FrontendLinks
}

// Seed runs once per start, before the server accepts requests. Everything one
// start does is a single transaction, and an advisory lock makes two starts at
// the same time take turns, so the company is created completely, once, or not
// at all.
//
// An existing company is recognised by GSTIN and only ever gains modules nobody
// has set and a permanent subscription. If that fails, the failure is logged
// and the server still starts: a running company must not go offline for it.
// A failed first creation is returned as an error and stops the start.
func Seed(ctx context.Context, database *gorm.DB, home config.HomeCPO, superadminEmail string, deps Dependencies) (Outcome, error) {
	if !home.Enabled {
		return OutcomeOff, nil
	}
	outcome := OutcomeOff
	existing := false
	err := database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "ev_cms_home_cpo_seed").Error; err != nil {
			return fmt.Errorf("lock home CPO seed: %w", err)
		}
		company, found, err := findByGSTIN(tx, home.GSTIN)
		if err != nil {
			return err
		}
		existing = found
		if !found {
			var others int64
			if err := tx.Model(&models.CPO{}).Count(&others).Error; err != nil {
				return fmt.Errorf("count CPOs: %w", err)
			}
			if others > 0 {
				outcome = OutcomeNoMatch
				return nil
			}
		}
		principal, ok, err := actor(tx, superadminEmail)
		if err != nil {
			return err
		}
		if !ok {
			outcome = OutcomeNoAdmin
			return nil
		}
		if !found {
			if !deps.MailEnabled {
				outcome = OutcomeMailOff
				return nil
			}
			company, err = create(ctx, tx, principal, home, deps)
			if err != nil {
				return err
			}
		}
		changed := false
		for _, item := range modules {
			granted, err := item.grantIfNeverSet(ctx, tx, principal, company)
			if err != nil {
				return fmt.Errorf("grant module %s: %w", item.key, err)
			}
			changed = changed || granted
		}
		// The outbox is not needed here: only the expiry worker sends
		// subscription mail.
		moved, err := ensurePermanentSubscription(ctx, tx, subscriptions.NewService(tx, deps.Events), principal, company, time.Now().UTC())
		if err != nil {
			return err
		}
		switch {
		case !found:
			outcome = OutcomeCreated
		case changed || moved:
			outcome = OutcomeFilled
		default:
			outcome = OutcomeComplete
		}
		return nil
	})
	if err != nil && existing && ctx.Err() == nil {
		log.Printf("home CPO seed: the company exists but its missing parts could not be added; the next start tries again: %v", err)
		return OutcomeNotRepaired, nil
	}
	if err != nil {
		return "", err
	}
	if line := logLine[outcome]; line != "" {
		log.Print("home CPO seed: " + line)
	}
	return outcome, nil
}

var logLine = map[Outcome]string{
	OutcomeCreated:  "company, admin, modules and permanent subscription created",
	OutcomeFilled:   "company found; missing modules or permanent subscription added",
	OutcomeComplete: "company found; nothing missing",
	OutcomeNoMatch:  "no CPO has the configured GSTIN and other CPOs exist, so nothing was created; check HOME_CPO_GSTIN",
	OutcomeMailOff:  "nothing created because MAIL_ENABLED is false; the next start with mail on creates the company",
	OutcomeNoAdmin:  "nothing done because there is no active SuperAdmin yet; the next start tries again",
}

func findByGSTIN(tx *gorm.DB, gstin string) (uuid.UUID, bool, error) {
	var company models.CPO
	err := tx.Select("id").Where("upper(btrim(gstin)) = ?", strings.ToUpper(strings.TrimSpace(gstin))).Take(&company).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("find home CPO: %w", err)
	}
	return company.ID, true, nil
}

// actor is the SuperAdmin every grant is recorded against: the configured one,
// or the longest-standing active one when that person has been deactivated.
func actor(tx *gorm.DB, email string) (auth.Principal, bool, error) {
	var ids []uuid.UUID
	if err := tx.Raw(`
		SELECT admin.user_id
		  FROM platform_admins admin
		  JOIN users person ON person.id = admin.user_id
		 WHERE admin.is_active AND person.is_active
		 ORDER BY (lower(btrim(person.email)) = lower(btrim(?))) DESC, admin.created_at, admin.user_id
		 LIMIT 1`, email).Scan(&ids).Error; err != nil {
		return auth.Principal{}, false, fmt.Errorf("find seeding SuperAdmin: %w", err)
	}
	if len(ids) == 0 {
		return auth.Principal{}, false, nil
	}
	return auth.Principal{Scope: constants.AuthScopePlatform, UserID: ids[0]}, true, nil
}

func create(ctx context.Context, tx *gorm.DB, principal auth.Principal, home config.HomeCPO, deps Dependencies) (uuid.UUID, error) {
	service := cpo.NewService(tx, deps.Outbox, deps.MailEnabled, "").
		WithFrontendLinks(deps.Frontend).
		WithPlatformEvents(deps.Events)
	created, err := service.Create(ctx, principal, createRequest(home))
	if err != nil {
		return uuid.Nil, fmt.Errorf("create home CPO: %w", err)
	}
	if _, err := service.Activate(ctx, principal, created.CPO.ID, cpo.LifecycleRequest{Reason: seedReason}); err != nil {
		return uuid.Nil, fmt.Errorf("activate home CPO: %w", err)
	}
	return created.CPO.ID, nil
}
