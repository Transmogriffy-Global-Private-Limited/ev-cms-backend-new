package homecpo

import (
	"context"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cow"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const seedReason = "Home company setup at startup"

// module is one switch a SuperAdmin can turn on for a CPO.
type module struct {
	key string
	// grantIfNeverSet turns the module on unless someone has already set it,
	// on or off, for this CPO. It reports whether it changed anything.
	grantIfNeverSet func(context.Context, *gorm.DB, auth.Principal, uuid.UUID) (bool, error)
}

// modules lists every CPO module. A new module must be added here, so the home
// company gets it on the first start after that deploy;
// TestModuleListMatchesDatabase fails when one is missing.
var modules = []module{
	{key: cow.ModuleKey, grantIfNeverSet: grantCoW},
}

func grantCoW(ctx context.Context, tx *gorm.DB, principal auth.Principal, cpoID uuid.UUID) (bool, error) {
	current, err := cow.GetPlatformEntitlement(ctx, tx, principal, cpoID)
	if err != nil {
		return false, err
	}
	if current.Version > 0 {
		return false, nil
	}
	enabled, neverSet := true, int64(0)
	_, err = cow.SetPlatformEntitlement(ctx, tx, principal, cpoID, cow.ChangeRequest{
		Enabled: &enabled, ExpectedVersion: &neverSet, Reason: seedReason,
	})
	return err == nil, err
}
