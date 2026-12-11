package driverauth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (f *driverFixture) staffUser() uuid.UUID {
	f.t.Helper()
	now := time.Now().UTC()
	user := models.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", PasswordHash: "not-used", FullName: "Staff Creator",
		IsActive: true, IsVerified: true, PasswordChangedAt: now, CreatedAt: now, UpdatedAt: now}
	if err := f.database.Create(&user).Error; err != nil {
		f.t.Fatal(err)
	}
	return user.ID
}

// A Driver created by CPO staff has no usable password. The first login is:
// forgot-password, then reset with the code and the recovery ID from the
// mail, then the normal password + OTP login.
func TestStaffCreatedDriverSetsPasswordThroughRecoveryPostgres(t *testing.T) {
	f := newDriverFixture(t, 1000)
	ctx := context.Background()
	cpo := f.createCPO(true)
	staff := f.staffUser()
	email := "staff-made-" + uuid.NewString() + "@example.com"
	phone := " +919800000123 "

	input, err := NormalizeNewAccount(NewAccount{Email: " " + strings.ToUpper(email) + " ", FullName: " Staff Made Driver ", Phone: &phone})
	if err != nil {
		t.Fatal(err)
	}
	if input.Email != email || input.FullName != "Staff Made Driver" || input.Phone == nil || *input.Phone != "+919800000123" {
		t.Fatalf("normalized = %+v", input)
	}
	var driverID uuid.UUID
	if err := f.database.Transaction(func(tx *gorm.DB) error {
		driverID, err = CreateAccountTx(tx, cpo.ID, staff, input, time.Now().UTC())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Same email again for this CPO is refused.
	err = f.database.Transaction(func(tx *gorm.DB) error {
		_, err := CreateAccountTx(tx, cpo.ID, staff, input, time.Now().UTC())
		return err
	})
	wantCode(t, err, "driver_already_registered")

	var audits int64
	f.database.Model(&models.AuditLog{}).Where("entity_id = ? AND action = 'COW_DRIVER_ACCOUNT_CREATED' AND user_id = ?", driverID, staff).Count(&audits)
	if audits != 1 {
		t.Fatalf("account-created audits = %d", audits)
	}

	// No password the Driver could know works before recovery.
	_, err = f.service.Login(ctx, cpo.AppID, LoginRequest{Email: email, Password: "DriverPassword!123"}, f.meta())
	wantCode(t, err, "invalid_credentials")

	if err := f.service.ForgotPassword(ctx, cpo.AppID, ForgotPasswordRequest{Email: email}, f.meta()); err != nil {
		t.Fatal(err)
	}
	reset := f.mail(resetMailTemplate, email)
	recoveryID, err := uuid.Parse(reset.ChallengeID)
	if err != nil || len(reset.Code) != 6 {
		t.Fatalf("reset mail payload = %+v (%v)", reset, err)
	}
	password := "DriverPassword!123"
	if err := f.service.ResetPassword(ctx, cpo.AppID, ResetPasswordRequest{ChallengeID: recoveryID, Code: reset.Code, NewPassword: password}, f.meta()); err != nil {
		t.Fatal(err)
	}
	tokens := f.login(cpo.AppID, email, password)
	if tokens.AccessToken == "" {
		t.Fatalf("tokens = %+v", tokens)
	}

	// Contact update: name and phone change, a blank phone clears it.
	blank := " "
	contact, err := NormalizeAccountContact(AccountContact{FullName: "Renamed Driver", Phone: &blank})
	if err != nil || contact.Phone != nil {
		t.Fatalf("contact = %+v, %v", contact, err)
	}
	var changed, ok bool
	if err := f.database.Transaction(func(tx *gorm.DB) error {
		changed, ok, err = UpdateAccountContactTx(tx, cpo.ID, driverID, staff, contact, time.Now().UTC())
		return err
	}); err != nil || !changed || !ok {
		t.Fatalf("update contact = %v %v %v", changed, ok, err)
	}
	if err := f.database.Transaction(func(tx *gorm.DB) error {
		changed, ok, err = UpdateAccountContactTx(tx, cpo.ID, driverID, staff, contact, time.Now().UTC())
		return err
	}); err != nil || changed || !ok {
		t.Fatalf("repeat update = %v %v %v, want unchanged", changed, ok, err)
	}
	if err := f.database.Transaction(func(tx *gorm.DB) error {
		changed, ok, err = UpdateAccountContactTx(tx, f.createCPO(true).ID, driverID, staff, contact, time.Now().UTC())
		return err
	}); err != nil || ok {
		t.Fatalf("other CPO update = %v %v %v, want not found", changed, ok, err)
	}
	var account driverAccount
	if err := f.database.Where("id = ?", driverID).Take(&account).Error; err != nil {
		t.Fatal(err)
	}
	if account.FullName != "Renamed Driver" || account.Phone != nil || account.Email != email {
		t.Fatalf("account after update = %+v", account)
	}
}

func TestNormalizeNewAccountRejectsBadInput(t *testing.T) {
	bad := "12"
	cases := []struct {
		input NewAccount
		code  string
	}{
		{NewAccount{Email: "not-an-email", FullName: "Driver"}, "invalid_email"},
		{NewAccount{Email: "d@example.com", FullName: "  "}, "invalid_full_name"},
		{NewAccount{Email: "d@example.com", FullName: strings.Repeat("x", 256)}, "invalid_full_name"},
		{NewAccount{Email: "d@example.com", FullName: "Driver", Phone: &bad}, "invalid_phone"},
	}
	for _, tc := range cases {
		_, err := NormalizeNewAccount(tc.input)
		wantCode(t, err, tc.code)
	}
}
