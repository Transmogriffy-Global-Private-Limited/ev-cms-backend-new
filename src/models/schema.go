package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type JSONB map[string]any

func (value JSONB) Value() (driver.Value, error) {
	if value == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(value)
}

func (value *JSONB) Scan(source any) error {
	var raw []byte
	switch typed := source.(type) {
	case nil:
		*value = JSONB{}
		return nil
	case []byte:
		raw = typed
	case string:
		raw = []byte(typed)
	default:
		return fmt.Errorf("scan JSONB from unsupported type %T", source)
	}

	if len(raw) == 0 {
		*value = JSONB{}
		return nil
	}
	return json.Unmarshal(raw, value)
}

// User is an administrative login identity for platform and CPO staff.
type User struct {
	ID                  uuid.UUID       `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Email               string          `gorm:"type:varchar(320);not null" json:"email"`
	PasswordHash        string          `gorm:"type:varchar(255);not null" json:"-"`
	FullName            string          `gorm:"type:varchar(255);not null" json:"full_name"`
	Phone               *string         `gorm:"type:varchar(32)" json:"phone,omitempty"`
	IsActive            bool            `gorm:"not null;default:true" json:"is_active"`
	IsVerified          bool            `gorm:"not null;default:false" json:"is_verified"`
	MFAEnabled          bool            `gorm:"not null;default:false" json:"mfa_enabled"`
	MustChangePassword  bool            `gorm:"not null;default:false" json:"must_change_password"`
	PasswordChangedAt   time.Time       `gorm:"not null" json:"password_changed_at"`
	FailedLoginAttempts int             `gorm:"not null;default:0" json:"-"`
	LockedUntil         *time.Time      `json:"-"`
	LastLoginAt         *time.Time      `json:"last_login_at,omitempty"`
	Settings            *UserSetting    `gorm:"foreignKey:UserID" json:"settings,omitempty"`
	PlatformAdmin       *PlatformAdmin  `gorm:"foreignKey:UserID" json:"platform_admin,omitempty"`
	CPOMemberships      []CPOMembership `gorm:"foreignKey:UserID" json:"cpo_memberships,omitempty"`
	CreatedAt           time.Time       `gorm:"not null" json:"created_at"`
	UpdatedAt           time.Time       `gorm:"not null" json:"updated_at"`
}

type UserSetting struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UserID    uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"user_id"`
	Settings  JSONB     `gorm:"type:jsonb;not null;default:'{}'" json:"settings"`
	CreatedAt time.Time `gorm:"not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}

// PlatformAdmin explicitly grants platform-superadmin authority.
type PlatformAdmin struct {
	UserID            uuid.UUID  `gorm:"type:uuid;primaryKey" json:"user_id"`
	User              User       `gorm:"foreignKey:UserID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"user,omitempty"`
	IsActive          bool       `gorm:"not null;default:true" json:"is_active"`
	StatusReason      string     `gorm:"type:varchar(500);not null" json:"status_reason"`
	StatusChangedAt   time.Time  `gorm:"not null" json:"status_changed_at"`
	StatusChangedByID *uuid.UUID `gorm:"column:status_changed_by_user_id;type:uuid;index" json:"status_changed_by_user_id,omitempty"`
	CreatedAt         time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"not null" json:"updated_at"`
}

// CPO is the tenant organization and data boundary. It carries
// the business-profile fields that were previously modeled as CPOProfile.
type CPO struct {
	ID                    uuid.UUID                `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Slug                  string                   `gorm:"type:varchar(80);not null" json:"slug"`
	BusinessName          string                   `gorm:"type:varchar(255);not null" json:"business_name"`
	CompanyType           constants.CPOCompanyType `gorm:"type:varchar(20);not null" json:"company_type"`
	GSTIN                 string                   `gorm:"type:varchar(15);not null" json:"gstin"`
	Address               string                   `gorm:"type:text;not null" json:"address"`
	City                  string                   `gorm:"type:varchar(100);not null" json:"city"`
	State                 constants.IndianState    `gorm:"type:varchar(100);not null" json:"state"`
	Pincode               string                   `gorm:"type:varchar(10);not null" json:"pincode"`
	Status                constants.CPOStatus      `gorm:"type:varchar(20);not null;default:'PENDING'" json:"status"`
	StatusReason          string                   `gorm:"type:varchar(500);not null" json:"status_reason"`
	StatusChangedAt       time.Time                `gorm:"not null" json:"status_changed_at"`
	StatusChangedByUserID *uuid.UUID               `gorm:"type:uuid;index" json:"status_changed_by_user_id,omitempty"`
	AppID                 string                   `gorm:"type:varchar(100);not null;uniqueIndex" json:"app_id"`
	AppIDMode             constants.CPOAppIDMode   `gorm:"type:varchar(20);not null;default:'DUMMY'" json:"app_id_mode"`
	AppIDUpdatedAt        time.Time                `gorm:"not null" json:"app_id_updated_at"`
	Memberships           []CPOMembership          `gorm:"foreignKey:CPOID" json:"memberships,omitempty"`
	UserGroups            []UserGroup              `gorm:"foreignKey:CPOID" json:"user_groups,omitempty"`
	Customers             []Customer               `gorm:"foreignKey:CPOID" json:"customers,omitempty"`
	Hubs                  []Hub                    `gorm:"foreignKey:CPOID" json:"hubs,omitempty"`
	GSTProfiles           []GST                    `gorm:"foreignKey:CPOID" json:"gst_profiles,omitempty"`
	Tariffs               []Tariff                 `gorm:"foreignKey:CPOID" json:"tariffs,omitempty"`
	CreatedAt             time.Time                `gorm:"not null" json:"created_at"`
	UpdatedAt             time.Time                `gorm:"not null" json:"updated_at"`
}

func (CPO) TableName() string {
	return "cpos"
}

// CPOMembership grants one fixed CPO-wide staff role to a user.
type CPOMembership struct {
	ID             uuid.UUID                  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID          uuid.UUID                  `gorm:"type:uuid;not null;uniqueIndex:uq_cpo_membership,priority:1;index" json:"cpo_id"`
	CPO            CPO                        `gorm:"foreignKey:CPOID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"cpo,omitempty"`
	UserID         uuid.UUID                  `gorm:"type:uuid;not null;uniqueIndex:uq_cpo_membership,priority:2;index" json:"user_id"`
	User           User                       `gorm:"foreignKey:UserID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"user,omitempty"`
	Role           constants.CPORole          `gorm:"type:varchar(20);not null" json:"role"`
	Status         constants.MembershipStatus `gorm:"type:varchar(20);not null;default:'ACTIVE'" json:"status"`
	IsPrimaryAdmin bool                       `gorm:"not null;default:false" json:"is_primary_admin"`
	CreatedAt      time.Time                  `gorm:"not null" json:"created_at"`
	UpdatedAt      time.Time                  `gorm:"not null" json:"updated_at"`
}

// CPOMembershipPermissionOverride is a narrow, auditable exception to the
// source-controlled role defaults.  DENY always wins over an ALLOW or role
// default so removing access is immediate and deterministic.
type CPOMembershipPermissionOverride struct {
	ID           uuid.UUID     `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	MembershipID uuid.UUID     `gorm:"type:uuid;not null;uniqueIndex:uq_cpo_membership_permission_override,priority:1;index" json:"membership_id"`
	Membership   CPOMembership `gorm:"foreignKey:MembershipID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	Permission   string        `gorm:"type:varchar(100);not null;uniqueIndex:uq_cpo_membership_permission_override,priority:2" json:"permission"`
	Effect       string        `gorm:"type:varchar(10);not null" json:"effect"`
	CreatedBy    uuid.UUID     `gorm:"type:uuid;not null" json:"created_by"`
	CreatedAt    time.Time     `gorm:"not null" json:"created_at"`
	UpdatedAt    time.Time     `gorm:"not null" json:"updated_at"`
}

type SupportTicketEvent struct {
	ID              uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	TicketID        uuid.UUID  `gorm:"type:uuid;not null;index" json:"ticket_id"`
	EventType       string     `gorm:"type:varchar(30);not null" json:"event_type"`
	ActorScope      string     `gorm:"type:varchar(20);not null" json:"actor_scope"`
	ActorUserID     *uuid.UUID `gorm:"type:uuid" json:"actor_user_id,omitempty"`
	ActorCustomerID *uuid.UUID `gorm:"type:uuid" json:"actor_customer_id,omitempty"`
	PreviousStatus  *string    `gorm:"type:varchar(20)" json:"previous_status,omitempty"`
	NextStatus      *string    `gorm:"type:varchar(20)" json:"next_status,omitempty"`
	Reason          *string    `gorm:"type:varchar(500)" json:"reason,omitempty"`
	IdempotencyKey  *string    `gorm:"type:varchar(120)" json:"-"`
	CreatedAt       time.Time  `gorm:"not null" json:"created_at"`
}

type UserGroup struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID        uuid.UUID `gorm:"type:uuid;not null;index" json:"cpo_id"`
	Name         string    `gorm:"type:varchar(100);not null" json:"name"`
	Description  string    `gorm:"type:text;not null;default:''" json:"description"`
	IsActive     bool      `gorm:"not null;default:true" json:"is_active"`
	Customers    []Customer
	Tariffs      []Tariff
	HubLinks     []UserGroupHub     `gorm:"foreignKey:UserGroupID" json:"hub_links,omitempty"`
	ChargerLinks []UserGroupCharger `gorm:"foreignKey:UserGroupID" json:"charger_links,omitempty"`
	CreatedAt    time.Time          `gorm:"not null" json:"created_at"`
	UpdatedAt    time.Time          `gorm:"not null" json:"updated_at"`
}

// Customer is a CPO-local app-user account. It owns its credentials and must
// never share authentication state with a global administrative User.
type Customer struct {
	ID                  uuid.UUID                `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID               uuid.UUID                `gorm:"type:uuid;not null;index" json:"cpo_id"`
	CPO                 CPO                      `gorm:"foreignKey:CPOID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"cpo,omitempty"`
	Email               string                   `gorm:"type:varchar(320);not null" json:"email"`
	PasswordHash        string                   `gorm:"type:varchar(255);not null" json:"-"`
	FullName            string                   `gorm:"type:varchar(255);not null" json:"full_name"`
	Phone               *string                  `gorm:"type:varchar(32)" json:"phone,omitempty"`
	IsVerified          bool                     `gorm:"not null;default:false" json:"is_verified"`
	FailedLoginAttempts int                      `gorm:"not null;default:0" json:"-"`
	LockedUntil         *time.Time               `gorm:"type:timestamptz" json:"-"`
	PasswordChangedAt   time.Time                `gorm:"type:timestamptz;not null" json:"password_changed_at"`
	LastLoginAt         *time.Time               `gorm:"type:timestamptz" json:"last_login_at,omitempty"`
	UserGroupID         *uuid.UUID               `gorm:"type:uuid;index" json:"user_group_id,omitempty"`
	UserGroup           *UserGroup               `gorm:"foreignKey:UserGroupID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"user_group,omitempty"`
	Status              constants.CustomerStatus `gorm:"type:varchar(20);not null;default:'ACTIVE'" json:"status"`
	// DeletedAt is set exactly when Status is DELETED (000110). It is a plain
	// time, not a GORM soft-delete marker: deleted customers stay readable.
	DeletedAt *time.Time `gorm:"type:timestamptz" json:"-"`
	// The current block (000110), set only while Status is BLOCKED.
	BlockedReason    *string                   `gorm:"type:varchar(500)" json:"-"`
	BlockedAt        *time.Time                `gorm:"type:timestamptz" json:"-"`
	BlockedByUserID  *uuid.UUID                `gorm:"type:uuid" json:"-"`
	Wallet           *Wallet                   `gorm:"foreignKey:CustomerID" json:"wallet,omitempty"`
	FavoriteHubs     []CustomerFavoriteHub     `gorm:"foreignKey:CustomerID" json:"favorite_hubs,omitempty"`
	FavoriteChargers []CustomerFavoriteCharger `gorm:"foreignKey:CustomerID" json:"favorite_chargers,omitempty"`
	CreatedAt        time.Time                 `gorm:"not null" json:"created_at"`
	UpdatedAt        time.Time                 `gorm:"not null" json:"updated_at"`
	Ratings          []CustomerRating          `gorm:"foreignKey:CustomerID" json:"ratings,omitempty"`
}

type Hub struct {
	ID              uuid.UUID             `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID           uuid.UUID             `gorm:"type:uuid;not null;index" json:"cpo_id"`
	CPO             CPO                   `gorm:"foreignKey:CPOID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"cpo,omitempty"`
	Name            string                `gorm:"type:varchar(255);not null" json:"name"`
	Address         string                `gorm:"type:text;not null" json:"address"`
	State           constants.IndianState `gorm:"not null;size:100"`
	Latitude        float64               `gorm:"type:numeric(10,8);not null" json:"latitude"`
	Longitude       float64               `gorm:"type:numeric(11,8);not null" json:"longitude"`
	Open24Hours     bool                  `gorm:"column:open_24_hours;not null;default:true" json:"open_24_hours"`
	SanctionLoad    float64               `gorm:"type:numeric(10,2);not null;default:0" json:"sanction_load"`
	CustomerVisible bool                  `gorm:"column:customer_visible;not null;default:false" json:"customer_visible"`
	GSTID           *uuid.UUID            `gorm:"type:uuid;index" json:"gst_id,omitempty"`
	GST             *GST                  `gorm:"foreignKey:GSTID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"gst,omitempty"`
	Chargers        []Charger             `gorm:"foreignKey:HubID" json:"chargers,omitempty"`
	Tariffs         []Tariff              `gorm:"foreignKey:HubID" json:"tariffs,omitempty"`
	Ratings         []CustomerRating      `gorm:"foreignKey:HubID" json:"ratings,omitempty"`
	CreatedAt       time.Time             `gorm:"not null" json:"created_at"`
	UpdatedAt       time.Time             `gorm:"not null" json:"updated_at"`
}

type Charger struct {
	ID                  uuid.UUID               `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID               uuid.UUID               `gorm:"type:uuid;not null;index" json:"cpo_id"`
	HubID               *uuid.UUID              `gorm:"type:uuid;index" json:"hub_id,omitempty"`
	Hub                 *Hub                    `gorm:"foreignKey:HubID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"hub,omitempty"`
	ChargerID           string                  `gorm:"type:varchar(6);not null" json:"charger_id"`
	OCPPIdentity        string                  `gorm:"type:varchar(255);not null" json:"ocpp_identity"`
	Vendor              *string                 `gorm:"type:varchar(100)" json:"vendor"`
	Model               *string                 `gorm:"type:varchar(100)" json:"model"`
	SerialNumber        string                  `gorm:"type:varchar(100);not null;default:''" json:"serial_number"`
	MaxPowerKW          float64                 `gorm:"type:numeric(8,2);not null;default:0" json:"max_power_kw"`
	Status              constants.ChargerStatus `gorm:"type:varchar(30);not null;default:'INACTIVE'" json:"status"`
	OCPPVersion         string                  `gorm:"type:varchar(20);not null;default:'1.6J'" json:"ocpp_version"`
	LastSeenAt          *time.Time              `json:"last_seen_at,omitempty"`
	ChargerName         string                  `gorm:"type:varchar(255);not null;default:''" json:"charger_name"`
	ChargerHostName     string                  `gorm:"type:varchar(255);not null;default:''" json:"charger_host_name"`
	ChargerHostPhoneNo  string                  `gorm:"type:varchar(20);not null;default:''" json:"charger_host_phone_no"`
	ChargerType         string                  `gorm:"type:varchar(100);not null;default:''" json:"charger_type"`
	Segment             string                  `gorm:"type:varchar(100);not null;default:''" json:"segment"`
	SubSegment          string                  `gorm:"type:varchar(100);not null;default:''" json:"sub_segment"`
	ChargerImage        string                  `gorm:"type:text;not null;default:''" json:"charger_image"`
	ChargerUseType      string                  `gorm:"type:varchar(100);not null;default:''" json:"charger_use_type"`
	NumberOfConnectors  int                     `gorm:"not null;default:1" json:"number_of_connectors"`
	Parking             string                  `gorm:"type:varchar(100);not null;default:''" json:"parking"`
	Protocol            string                  `gorm:"type:varchar(50);not null;default:'OCPP 1.6J'" json:"protocol"`
	TwentyFourSevenOpen bool                    `gorm:"column:twenty_four_seven_open_status;not null;default:false" json:"twenty_four_seven_open_status"`
	CustomerVisibility  bool                    `gorm:"column:customer_visibility;not null;default:false" json:"customer_visibility"`
	// UsageScope is the CPO's tag: ANY, HUB_ONLY or COW_ONLY (constants.ChargerUsage*).
	UsageScope string `gorm:"type:varchar(10);not null;default:'ANY'" json:"usage_scope"`
	// DeploymentMode is FIXED or MOBILE (in a live CoW Unit). Read-only here:
	// only the CoW fleet machinery changes it.
	DeploymentMode string           `gorm:"->;type:varchar(10)" json:"deployment_mode"`
	Connectors     []Connector      `gorm:"foreignKey:ChargerID" json:"connectors,omitempty"`
	Tariffs        []Tariff         `gorm:"foreignKey:ChargerID" json:"tariffs,omitempty"`
	Ratings        []CustomerRating `gorm:"foreignKey:ChargerID" json:"ratings,omitempty"`
	CreatedAt      time.Time        `gorm:"not null" json:"created_at"`
	UpdatedAt      time.Time        `gorm:"not null" json:"updated_at"`
}

type Connector struct {
	ID                     uuid.UUID               `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID                  uuid.UUID               `gorm:"type:uuid;not null;index" json:"cpo_id"`
	ChargerID              uuid.UUID               `gorm:"type:uuid;not null;index" json:"charger_id"`
	Charger                Charger                 `gorm:"foreignKey:ChargerID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"charger,omitempty"`
	ConnectorNumber        int                     `gorm:"not null" json:"connector_number"`
	ConnectorType          string                  `gorm:"type:varchar(50);not null" json:"connector_type"`
	ConnectorTotalCapacity float64                 `gorm:"type:numeric(10,2);not null;default:0" json:"connector_total_capacity"`
	Status                 constants.ChargerStatus `gorm:"type:varchar(30);not null;default:'INACTIVE'" json:"status"`
	CreatedAt              time.Time               `gorm:"not null" json:"created_at"`
	UpdatedAt              time.Time               `gorm:"not null" json:"updated_at"`
}

type UserGroupHub struct {
	CPOID       uuid.UUID `gorm:"type:uuid;primaryKey" json:"cpo_id"`
	UserGroupID uuid.UUID `gorm:"type:uuid;primaryKey" json:"user_group_id"`
	HubID       uuid.UUID `gorm:"type:uuid;primaryKey" json:"hub_id"`
	CreatedAt   time.Time `gorm:"not null" json:"created_at"`
}

type UserGroupCharger struct {
	CPOID       uuid.UUID `gorm:"type:uuid;primaryKey" json:"cpo_id"`
	UserGroupID uuid.UUID `gorm:"type:uuid;primaryKey" json:"user_group_id"`
	ChargerID   uuid.UUID `gorm:"type:uuid;primaryKey" json:"charger_id"`
	CreatedAt   time.Time `gorm:"not null" json:"created_at"`
}

type CustomerFavoriteHub struct {
	CPOID      uuid.UUID `gorm:"type:uuid;primaryKey" json:"cpo_id"`
	CustomerID uuid.UUID `gorm:"type:uuid;primaryKey" json:"customer_id"`
	HubID      uuid.UUID `gorm:"type:uuid;primaryKey" json:"hub_id"`
	CreatedAt  time.Time `gorm:"not null" json:"created_at"`
}

type CustomerFavoriteCharger struct {
	CPOID      uuid.UUID `gorm:"type:uuid;primaryKey" json:"cpo_id"`
	CustomerID uuid.UUID `gorm:"type:uuid;primaryKey" json:"customer_id"`
	ChargerID  uuid.UUID `gorm:"type:uuid;primaryKey" json:"charger_id"`
	CreatedAt  time.Time `gorm:"not null" json:"created_at"`
}

type GST struct {
	ID        uuid.UUID             `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID     uuid.UUID             `gorm:"type:uuid;not null;index" json:"cpo_id"`
	Name      string                `gorm:"type:varchar(100);not null" json:"name"`
	State     constants.IndianState `gorm:"type:varchar(255)" json:"state"`
	SGSTRate  *decimal.Decimal      `gorm:"type:numeric(5,2)" json:"sgst_rate"`
	CGSTRate  *decimal.Decimal      `gorm:"type:numeric(5,2)" json:"cgst_rate"`
	IGSTRate  *decimal.Decimal      `gorm:"type:numeric(5,2)" json:"igst_rate"`
	IsActive  bool                  `gorm:"not null;default:true" json:"is_active"`
	CreatedAt time.Time             `gorm:"not null" json:"created_at"`
	UpdatedAt time.Time             `gorm:"not null" json:"updated_at"`
}

func (GST) TableName() string {
	return "gsts"
}

type Tariff struct {
	ID            uuid.UUID                      `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID         uuid.UUID                      `gorm:"type:uuid;not null;index" json:"cpo_id"`
	HubID         *uuid.UUID                     `gorm:"type:uuid;index" json:"hub_id,omitempty"`
	Hub           *Hub                           `gorm:"foreignKey:HubID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"hub,omitempty"`
	AssignedTo    constants.TariffAssignmentType `gorm:"column:assigned_to;type:tariff_assignment_type;not null" json:"assigned_to"`
	ChargerID     *uuid.UUID                     `gorm:"type:uuid;index" json:"charger_id,omitempty"`
	Charger       *Charger                       `gorm:"foreignKey:ChargerID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"charger,omitempty"`
	UserGroupID   *uuid.UUID                     `gorm:"type:uuid;index" json:"user_group_id,omitempty"`
	UserGroup     *UserGroup                     `gorm:"foreignKey:UserGroupID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"user_group,omitempty"`
	PricePerUnit  decimal.Decimal                `gorm:"column:price_per_unit;type:numeric(12,4);not null" json:"price_per_unit"`
	IdleFeePerMin decimal.Decimal                `gorm:"type:numeric(12,4);not null;default:0" json:"idle_fee_per_min"`
	Currency      string                         `gorm:"type:char(3);not null;default:'INR'" json:"currency"`
	IsActive      bool                           `gorm:"not null;default:true" json:"is_active"`
	StartDate     *time.Time                     `gorm:"type:timestamptz;index" json:"start_date,omitempty"`
	EndDate       *time.Time                     `gorm:"type:timestamptz;index" json:"end_date,omitempty"`
	TariffType    *constants.TariffType          `gorm:"type:tariff_type" json:"tariff_type,omitempty"`
	PriceType     *constants.PriceType           `gorm:"type:price_type" json:"price_type,omitempty"`
	Units         *constants.Unit                `gorm:"type:units" json:"units,omitempty"`
	CreatedAt     time.Time                      `gorm:"not null" json:"created_at"`
	UpdatedAt     time.Time                      `gorm:"not null" json:"updated_at"`
}

type Wallet struct {
	ID           uuid.UUID       `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID        uuid.UUID       `gorm:"type:uuid;not null;index" json:"cpo_id"`
	CustomerID   uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex" json:"customer_id"`
	Customer     Customer        `gorm:"foreignKey:CustomerID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"customer,omitempty"`
	Balance      decimal.Decimal `gorm:"type:numeric(14,2);not null;default:0" json:"balance"`
	Currency     string          `gorm:"type:char(3);not null;default:'INR'" json:"currency"`
	Transactions []WalletTransaction
	CreatedAt    time.Time `gorm:"not null" json:"created_at"`
	UpdatedAt    time.Time `gorm:"not null" json:"updated_at"`
}

type ChargingSession struct {
	ID               uuid.UUID            `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID            uuid.UUID            `gorm:"type:uuid;not null;index" json:"cpo_id"`
	StartIntentID    *uuid.UUID           `gorm:"type:uuid;uniqueIndex" json:"start_intent_id,omitempty"`
	StartIntent      *ChargingStartIntent `gorm:"foreignKey:StartIntentID;references:ID" json:"-"`
	TraceID          *uuid.UUID           `gorm:"type:uuid;uniqueIndex" json:"trace_id,omitempty"`
	HALTransactionID *uuid.UUID           `gorm:"type:uuid;uniqueIndex" json:"hal_transaction_id,omitempty"`
	TransactionID    int64                `gorm:"type:bigint;not null;index" json:"transaction_id"`
	CustomerID       uuid.UUID            `gorm:"type:uuid;not null;index" json:"customer_id"`
	Customer         Customer             `gorm:"foreignKey:CustomerID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"customer,omitempty"`
	ChargerID        uuid.UUID            `gorm:"type:uuid;not null;index" json:"charger_id"`
	Charger          Charger              `gorm:"foreignKey:ChargerID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"charger,omitempty"`
	ConnectorID      uuid.UUID            `gorm:"type:uuid;not null;index" json:"connector_id"`
	Connector        Connector            `gorm:"foreignKey:ConnectorID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"connector,omitempty"`
	// TariffID is NULL only for a session started on a CoW Zone site (the
	// Zone price sheet is on its start intent); the zero UUID is never stored.
	TariffID               uuid.UUID               `gorm:"type:uuid;default:null;index" json:"tariff_id"`
	Tariff                 Tariff                  `gorm:"foreignKey:TariffID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"tariff,omitempty"`
	StartTime              time.Time               `gorm:"not null" json:"start_time"`
	EndTime                *time.Time              `json:"end_time,omitempty"`
	MeterStartWh           int64                   `gorm:"not null" json:"meter_start_wh"`
	MeterStopWh            *int64                  `json:"meter_stop_wh,omitempty"`
	LatestMeterWh          *int64                  `gorm:"type:bigint" json:"latest_meter_wh,omitempty"`
	MeterObservedAt        *time.Time              `gorm:"type:timestamptz" json:"meter_observed_at,omitempty"`
	MeterSequence          int64                   `gorm:"type:bigint;not null;default:0" json:"meter_sequence"`
	InitialSoCPercent      *decimal.Decimal        `gorm:"column:initial_soc_percent;type:numeric(6,3)" json:"initial_soc_percent,omitempty"`
	LatestSoCPercent       *decimal.Decimal        `gorm:"column:latest_soc_percent;type:numeric(6,3)" json:"latest_soc_percent,omitempty"`
	SoCObservedAt          *time.Time              `gorm:"column:soc_observed_at;type:timestamptz" json:"soc_observed_at,omitempty"`
	SoCSequence            int64                   `gorm:"column:soc_sequence;type:bigint;not null;default:0" json:"soc_sequence"`
	TotalKWh               decimal.Decimal         `gorm:"column:total_kwh;type:numeric(14,3);not null;default:0" json:"total_kwh"`
	TotalAmount            decimal.Decimal         `gorm:"type:numeric(14,2);not null;default:0" json:"total_amount"`
	Currency               string                  `gorm:"type:char(3);not null;default:'INR'" json:"currency"`
	StopReason             *string                 `gorm:"type:varchar(50)" json:"stop_reason,omitempty"`
	RequestedStopInitiator *string                 `gorm:"type:varchar(50)" json:"requested_stop_initiator,omitempty"`
	RequestedStopReason    *string                 `gorm:"type:varchar(100)" json:"requested_stop_reason,omitempty"`
	OCPPStopReason         *string                 `gorm:"type:varchar(50)" json:"ocpp_stop_reason,omitempty"`
	TariffSnapshot         JSONB                   `gorm:"type:jsonb;not null;default:'{}'" json:"tariff_snapshot"`
	TaxSnapshot            JSONB                   `gorm:"type:jsonb;not null;default:'{}'" json:"tax_snapshot"`
	Status                 constants.SessionStatus `gorm:"type:varchar(30);not null;default:'ACTIVE'" json:"status"`
	SettlementStatus       string                  `gorm:"type:varchar(32);not null;default:'PENDING'" json:"settlement_status"`
	// SettledAt is set only by the authoritative transaction that first makes
	// the commercial session final. It is intentionally distinct from end_time
	// and updated_at so downstream rollout policy never guesses finality.
	SettledAt *time.Time `gorm:"type:timestamptz" json:"settled_at,omitempty"`
	// LastHALFactAt is when CMS last accepted a charger fact (start, meter or
	// SoC) for the session, on the CMS clock. Stuck-session silence is
	// measured from it (ADR 0018 rule 21).
	LastHALFactAt *time.Time `gorm:"column:last_hal_fact_at;type:timestamptz" json:"last_hal_fact_at,omitempty"`
	// ClosedBy is set only when CMS ended the session before the charger
	// confirmed it: AUTO_STUCK, CUSTOMER or CPO_STAFF.
	ClosedBy            *string    `gorm:"type:varchar(16)" json:"closed_by,omitempty"`
	ClosedAt            *time.Time `gorm:"type:timestamptz" json:"closed_at,omitempty"`
	CloseReason         *string    `gorm:"type:varchar(200)" json:"close_reason,omitempty"`
	ClosedByActorID     *uuid.UUID `gorm:"type:uuid" json:"closed_by_actor_id,omitempty"`
	CloseTimeoutMinutes *int       `gorm:"type:integer" json:"close_timeout_minutes,omitempty"`
	// StopAcceptedAt/StopAcceptedMeterWh: the first time the charger answered
	// a stop with Accepted, and the meter it had reached then (rule 23).
	StopAcceptedAt      *time.Time `gorm:"type:timestamptz" json:"stop_accepted_at,omitempty"`
	StopAcceptedMeterWh *int64     `gorm:"type:bigint" json:"stop_accepted_meter_wh,omitempty"`
	// StopIgnoredAt is set when the charger kept charging after accepting the
	// stop, or later no longer knew the transaction. Billing then stops at
	// the accepted meter and time.
	StopIgnoredAt *time.Time `gorm:"type:timestamptz" json:"stop_ignored_at,omitempty"`
	// MeterChangedAt is the CMS clock of the last meter reading that rose.
	MeterChangedAt *time.Time `gorm:"type:timestamptz" json:"meter_changed_at,omitempty"`
	// Believable*: the newest reading the charger could physically have
	// delivered by then (rule 19).
	BelievableMeterWh *int64     `gorm:"type:bigint" json:"-"`
	BelievableMeterAt *time.Time `gorm:"type:timestamptz" json:"-"`
	// Reported* and BillLimited* are set together when the charger reported
	// an impossible reading: MeterStopWh, EndTime, TotalKWh and TotalAmount
	// then hold what was billed, Reported* what the charger said (rule 19).
	ReportedMeterStopWh *int64     `gorm:"type:bigint" json:"-"`
	ReportedEndTime     *time.Time `gorm:"type:timestamptz" json:"-"`
	BillLimitedReason   *string    `gorm:"type:varchar(32)" json:"-"`
	BillLimitedAt       *time.Time `gorm:"type:timestamptz" json:"-"`
	// CloseRequest* remember a staff close our charger link could not answer
	// (rule 21); CloseRequestDroppedAt is set when the charger was still
	// charging once the link was back.
	CloseRequestedAt      *time.Time `gorm:"type:timestamptz" json:"-"`
	CloseRequestedBy      *uuid.UUID `gorm:"type:uuid" json:"-"`
	CloseRequestReason    *string    `gorm:"type:varchar(200)" json:"-"`
	CloseRequestDroppedAt *time.Time `gorm:"type:timestamptz" json:"-"`
	// RoamingBookingID is the CoW ROAMING booking that owns the session
	// (ADR 0018 rule 18); NULL for hub and FIXED sessions. Never serialized.
	RoamingBookingID *uuid.UUID `gorm:"type:uuid" json:"-"`
	// Late* record what the charger reported after a CMS close (rule 22).
	LateMeterStopWh    *int64              `gorm:"type:bigint" json:"late_meter_stop_wh,omitempty"`
	LateCompletedAt    *time.Time          `gorm:"type:timestamptz" json:"late_completed_at,omitempty"`
	LateAmount         *decimal.Decimal    `gorm:"type:numeric(14,2)" json:"late_amount,omitempty"`
	LateStatus         *string             `gorm:"type:varchar(32)" json:"late_status,omitempty"`
	WalletTransactions []WalletTransaction `gorm:"foreignKey:SessionID" json:"wallet_transactions,omitempty"`
	Payment            *Payment            `gorm:"foreignKey:SessionID" json:"payment,omitempty"`
	Ratings            []CustomerRating    `gorm:"foreignKey:SessionID" json:"ratings,omitempty"`
	CreatedAt          time.Time           `gorm:"not null" json:"created_at"`
	UpdatedAt          time.Time           `gorm:"not null" json:"updated_at"`
}

// ChargingReconciliationCursor is scheduler metadata, not charging truth. Its
// stable circular position prevents a bounded HAL recovery pass from starving
// later open sessions without overloading ChargingSession.UpdatedAt.
type ChargingReconciliationCursor struct {
	Name          string     `gorm:"type:varchar(64);primaryKey" json:"-"`
	LastSessionID *uuid.UUID `gorm:"type:uuid" json:"-"`
	UpdatedAt     time.Time  `gorm:"not null" json:"-"`
}

func (ChargingReconciliationCursor) TableName() string { return "charging_reconciliation_cursors" }

// ChargingStartIntent is the durable CMS decision and commercial reservation
// made before a command crosses the service boundary. It is not OCPP start
// truth and cannot materialize a session by itself.
type ChargingStartIntent struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	TraceID     *uuid.UUID `gorm:"type:uuid;uniqueIndex" json:"trace_id,omitempty"`
	CPOID       uuid.UUID  `gorm:"type:uuid;not null;index" json:"cpo_id"`
	CustomerID  uuid.UUID  `gorm:"type:uuid;not null;index" json:"customer_id"`
	ChargerID   uuid.UUID  `gorm:"type:uuid;not null;index" json:"charger_id"`
	ConnectorID uuid.UUID  `gorm:"type:uuid;not null;index" json:"connector_id"`
	WalletID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"wallet_id"`
	// TariffID is NULL for a COW_ZONE site (priced by a Zone price sheet);
	// the zero UUID is never stored.
	TariffID            uuid.UUID                     `gorm:"type:uuid;default:null;index" json:"tariff_id"`
	Status              constants.StartIntentStatus   `gorm:"type:varchar(32);not null;index" json:"status"`
	CredentialHash      string                        `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	CredentialExpiresAt time.Time                     `gorm:"type:timestamptz;not null" json:"credential_expires_at"`
	CommandExpiresAt    time.Time                     `gorm:"type:timestamptz;not null" json:"command_expires_at"`
	EnergyLimitWh       int64                         `gorm:"type:bigint;not null" json:"energy_limit_wh"`
	EnergyLimitSource   constants.ChargingLimitSource `gorm:"type:varchar(32);not null;default:'NONE'" json:"energy_limit_source"`
	MaxDurationSeconds  int64                         `gorm:"type:bigint;not null" json:"max_duration_seconds"`
	DurationLimitSource constants.ChargingLimitSource `gorm:"type:varchar(32);not null;default:'NONE'" json:"duration_limit_source"`
	LimitType           constants.ChargingLimitType   `gorm:"type:varchar(16);not null;default:'AUTO'" json:"limit_type"`
	RequestedLimitValue *decimal.Decimal              `gorm:"type:numeric(14,3)" json:"requested_limit_value,omitempty"`
	TariffSnapshot      JSONB                         `gorm:"type:jsonb;not null" json:"tariff_snapshot"`
	TaxSnapshot         JSONB                         `gorm:"type:jsonb;not null" json:"tax_snapshot"`
	// Charging site evidence (CoW slice 11). HUB rows leave the CoW fields
	// NULL; a COW_ZONE row carries the Unit, Zone version and Zone price
	// sheet version it was priced with and the frozen service location.
	ChargingSiteKind        string     `gorm:"type:varchar(16);not null;default:'HUB'" json:"charging_site_kind"`
	CowUnitID               *uuid.UUID `gorm:"type:uuid" json:"cow_unit_id,omitempty"`
	CowZoneID               *uuid.UUID `gorm:"type:uuid" json:"cow_zone_id,omitempty"`
	CowZoneVersion          *int64     `gorm:"type:bigint" json:"cow_zone_version,omitempty"`
	CowPriceSheetID         *uuid.UUID `gorm:"type:uuid" json:"cow_price_sheet_id,omitempty"`
	CowPriceVersion         *int64     `gorm:"type:bigint" json:"cow_price_version,omitempty"`
	ServiceLocationSnapshot *JSONB     `gorm:"type:jsonb" json:"service_location_snapshot,omitempty"`
	// RoamingBookingID is the CoW ROAMING booking the start belongs to; NULL
	// for hub and FIXED starts. Never serialized.
	RoamingBookingID      *uuid.UUID `gorm:"type:uuid" json:"-"`
	MaterializedSessionID *uuid.UUID `gorm:"type:uuid;uniqueIndex" json:"materialized_session_id,omitempty"`
	HALCommandID          *uuid.UUID `gorm:"type:uuid" json:"hal_command_id,omitempty"`
	CreatedAt             time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt             time.Time  `gorm:"not null" json:"updated_at"`
}

type WalletHold struct {
	ID            uuid.UUID                  `gorm:"type:uuid;primaryKey" json:"id"`
	CPOID         uuid.UUID                  `gorm:"type:uuid;not null;index" json:"cpo_id"`
	WalletID      uuid.UUID                  `gorm:"type:uuid;not null;index" json:"wallet_id"`
	StartIntentID uuid.UUID                  `gorm:"type:uuid;not null;uniqueIndex" json:"start_intent_id"`
	Amount        decimal.Decimal            `gorm:"type:numeric(14,2);not null" json:"amount"`
	Currency      string                     `gorm:"type:char(3);not null" json:"currency"`
	Status        constants.WalletHoldStatus `gorm:"type:varchar(32);not null;index" json:"status"`
	CapturedAt    *time.Time                 `gorm:"type:timestamptz" json:"captured_at,omitempty"`
	ReleasedAt    *time.Time                 `gorm:"type:timestamptz" json:"released_at,omitempty"`
	CreatedAt     time.Time                  `gorm:"not null" json:"created_at"`
	UpdatedAt     time.Time                  `gorm:"not null" json:"updated_at"`
}

type HALCommandRecord struct {
	CMSCommandID      uuid.UUID  `gorm:"type:uuid;primaryKey" json:"cms_command_id"`
	TraceID           *uuid.UUID `gorm:"type:uuid;index" json:"trace_id,omitempty"`
	CPOID             uuid.UUID  `gorm:"type:uuid;not null;index" json:"cpo_id"`
	Kind              string     `gorm:"type:varchar(8);not null" json:"kind"`
	StartIntentID     *uuid.UUID `gorm:"type:uuid;uniqueIndex" json:"start_intent_id,omitempty"`
	ChargingSessionID *uuid.UUID `gorm:"type:uuid;index" json:"charging_session_id,omitempty"`
	HALCommandID      *uuid.UUID `gorm:"type:uuid;uniqueIndex" json:"hal_command_id,omitempty"`
	State             string     `gorm:"type:varchar(32);not null;index" json:"state"`
	CommandExpiresAt  time.Time  `gorm:"type:timestamptz;not null" json:"command_expires_at"`
	LastErrorCategory string     `gorm:"type:varchar(64);not null;default:''" json:"last_error_category"`
	LastErrorDetail   string     `gorm:"type:varchar(500);not null;default:''" json:"last_error_detail"`
	CreatedAt         time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"not null" json:"updated_at"`
}

// ChargerOperation is the CPO-control audit/recovery record. It deliberately
// does not reuse HALCommandRecord because no generic charger operation has a
// charging-session, hold, or settlement meaning.
type ChargerOperation struct {
	ID              uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	TraceID         uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex" json:"trace_id"`
	CPOID           uuid.UUID  `gorm:"type:uuid;not null;index" json:"cpo_id"`
	ChargerID       uuid.UUID  `gorm:"type:uuid;not null;index" json:"charger_id"`
	ConnectorID     *uuid.UUID `gorm:"type:uuid;index" json:"connector_id,omitempty"`
	ActorUserID     uuid.UUID  `gorm:"type:uuid;not null;index" json:"actor_user_id"`
	IdempotencyKey  string     `gorm:"type:varchar(128);not null" json:"-"`
	RequestDigest   string     `gorm:"type:char(64);not null" json:"-"`
	CorrelationID   string     `gorm:"type:varchar(64);not null" json:"correlation_id"`
	Kind            string     `gorm:"type:varchar(32);not null;index" json:"kind"`
	Parameters      JSONB      `gorm:"type:jsonb;not null;default:'{}'" json:"-"`
	HALOperationID  *uuid.UUID `gorm:"type:uuid;uniqueIndex" json:"hal_operation_id,omitempty"`
	State           string     `gorm:"type:varchar(32);not null;index" json:"state"`
	OCPPResult      string     `gorm:"type:varchar(64);not null;default:''" json:"ocpp_result,omitempty"`
	FailureCategory string     `gorm:"type:varchar(64);not null;default:''" json:"failure_category,omitempty"`
	CreatedAt       time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt       time.Time  `gorm:"not null" json:"updated_at"`
	CompletedAt     *time.Time `gorm:"type:timestamptz" json:"completed_at,omitempty"`

	// Frozen destination and fenced CMS delivery/recovery state.
	DispatchChargerIdentity *string    `gorm:"type:text" json:"-"`
	DispatchConnectorNumber *int       `json:"-"`
	DispatchClaimToken      *uuid.UUID `gorm:"type:uuid" json:"-"`
	DispatchClaimExpiresAt  *time.Time `gorm:"type:timestamptz" json:"-"`
	DeliveryAttemptedAt     *time.Time `gorm:"type:timestamptz" json:"-"`
	RecoveryToken           *uuid.UUID `gorm:"type:uuid" json:"-"`
	RecoveryAfter           time.Time  `gorm:"not null;default:now()" json:"-"`
}

// ChargingTraceEvent stores immutable diagnostic evidence. It never owns
// session, connector, billing, or command state.
type ChargingTraceEvent struct {
	ID                     uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	TraceID                uuid.UUID  `gorm:"type:uuid;not null;index" json:"trace_id"`
	CPOID                  uuid.UUID  `gorm:"type:uuid;not null;index" json:"cpo_id"`
	SessionID              *uuid.UUID `gorm:"type:uuid;index" json:"session_id,omitempty"`
	Source                 string     `gorm:"type:varchar(32);not null" json:"source"`
	Target                 string     `gorm:"type:varchar(32);not null" json:"target"`
	Category               string     `gorm:"type:varchar(48);not null" json:"category"`
	Protocol               string     `gorm:"type:varchar(24);not null" json:"protocol"`
	Phase                  string     `gorm:"type:varchar(24);not null" json:"phase"`
	Summary                string     `gorm:"type:varchar(200);not null" json:"summary"`
	OccurredAt             time.Time  `gorm:"type:timestamptz;not null" json:"occurred_at"`
	RecordedAt             time.Time  `gorm:"type:timestamptz;not null" json:"recorded_at"`
	StateBefore            string     `gorm:"type:varchar(64);not null;default:''" json:"state_before,omitempty"`
	StateAfter             string     `gorm:"type:varchar(64);not null;default:''" json:"state_after,omitempty"`
	CorrelationID          string     `gorm:"type:varchar(128);not null;default:''" json:"correlation_id,omitempty"`
	Data                   JSONB      `gorm:"type:jsonb;not null;default:'{}'" json:"data"`
	ImmutableContentSHA256 string     `gorm:"column:immutable_content_sha256;type:varchar(64);not null;default:''" json:"-"`
	// PostgreSQL owns this replay cursor through migration 000060's sequence.
	// GORM may scan it, but must never include it in INSERT or UPDATE writes.
	IngestionSequence int64 `gorm:"column:ingestion_sequence;->" json:"-"`
}

func (ChargingTraceEvent) TableName() string { return "charging_trace_events" }

// ChargingTrace is the CMS-local root for immutable diagnostic evidence. It
// is never consulted to establish charging, billing, or connector authority.
type ChargingTrace struct {
	TraceID               uuid.UUID  `gorm:"column:trace_id;type:uuid;primaryKey" json:"trace_id"`
	CPOID                 uuid.UUID  `gorm:"column:cpo_id;type:uuid;not null;index" json:"cpo_id"`
	CMSStartIntentID      *uuid.UUID `gorm:"column:cms_start_intent_id;type:uuid" json:"cms_start_intent_id,omitempty"`
	CMSChargingSessionID  *uuid.UUID `gorm:"column:cms_charging_session_id;type:uuid" json:"cms_charging_session_id,omitempty"`
	CMSCommandID          *uuid.UUID `gorm:"column:cms_command_id;type:uuid" json:"cms_command_id,omitempty"`
	CMSChargerOperationID *uuid.UUID `gorm:"column:cms_charger_operation_id;type:uuid" json:"cms_charger_operation_id,omitempty"`
	HALChargerOperationID *uuid.UUID `gorm:"column:hal_charger_operation_id;type:uuid" json:"hal_charger_operation_id,omitempty"`
	HALTransactionID      *uuid.UUID `gorm:"column:hal_transaction_id;type:uuid" json:"hal_transaction_id,omitempty"`
	OCPPTransactionID     *int64     `gorm:"column:ocpp_transaction_id;type:bigint" json:"ocpp_transaction_id,omitempty"`
	ChargerOCPPIdentity   string     `gorm:"column:charger_ocpp_identity;type:varchar(255);not null" json:"charger_ocpp_identity"`
	OCPPConnectorNumber   int        `gorm:"column:ocpp_connector_number;not null" json:"ocpp_connector_number"`
	CreatedAt             time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt             time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (ChargingTrace) TableName() string { return "charging_traces" }

type HALFactReceipt struct {
	FactID      uuid.UUID `gorm:"type:uuid;primaryKey" json:"fact_id"`
	FactType    string    `gorm:"type:varchar(64);not null" json:"fact_type"`
	Digest      string    `gorm:"type:char(64);not null" json:"digest"`
	OccurredAt  time.Time `gorm:"type:timestamptz;not null" json:"occurred_at"`
	Payload     JSONB     `gorm:"type:jsonb;not null" json:"payload"`
	ProcessedAt time.Time `gorm:"type:timestamptz;not null" json:"processed_at"`
}

type HALChargerMapping struct {
	CMSChargerID          uuid.UUID  `gorm:"type:uuid;primaryKey" json:"cms_charger_id"`
	CPOID                 uuid.UUID  `gorm:"type:uuid;not null;index" json:"cpo_id"`
	ChargerOCPPIdentity   string     `gorm:"type:varchar(255);not null;uniqueIndex" json:"charger_ocpp_identity"`
	SyncState             string     `gorm:"type:varchar(32);not null;index" json:"sync_state"`
	LastSyncError         string     `gorm:"type:varchar(500);not null;default:''" json:"last_sync_error"`
	LastSyncErrorCategory string     `gorm:"type:varchar(32);not null;default:''" json:"last_sync_error_category"`
	LastSyncHTTPStatus    *int       `gorm:"column:last_sync_http_status" json:"last_sync_http_status,omitempty"`
	LastSyncProviderCode  string     `gorm:"type:varchar(128);not null;default:''" json:"last_sync_provider_code"`
	LastSyncCorrelationID *uuid.UUID `gorm:"type:uuid" json:"last_sync_correlation_id,omitempty"`
	LastSyncOperation     string     `gorm:"type:varchar(64);not null;default:''" json:"last_sync_operation"`
	LastSynchronizedAt    *time.Time `gorm:"type:timestamptz" json:"last_synchronized_at,omitempty"`
	CreatedAt             time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt             time.Time  `gorm:"not null" json:"updated_at"`
}

type HALChargerRuntime struct {
	CMSChargerID         uuid.UUID `gorm:"type:uuid;primaryKey" json:"cms_charger_id"`
	CPOID                uuid.UUID `gorm:"type:uuid;not null;index" json:"cpo_id"`
	ConnectionState      string    `gorm:"type:varchar(16);not null" json:"connection_state"`
	ConnectionGeneration int64     `gorm:"type:bigint;not null" json:"connection_generation"`
	ConnectionSequence   int64     `gorm:"type:bigint;not null" json:"connection_sequence"`
	ObservedAt           time.Time `gorm:"type:timestamptz;not null" json:"observed_at"`
	UpdatedAt            time.Time `gorm:"not null" json:"updated_at"`
}

func (HALChargerRuntime) TableName() string {
	return "hal_charger_runtime"
}

type HALConnectorRuntime struct {
	CMSConnectorID          uuid.UUID `gorm:"type:uuid;primaryKey" json:"cms_connector_id"`
	CMSChargerID            uuid.UUID `gorm:"type:uuid;not null;index" json:"cms_charger_id"`
	CPOID                   uuid.UUID `gorm:"type:uuid;not null;index" json:"cpo_id"`
	OCPPConnectorStatus     string    `gorm:"type:varchar(32);not null" json:"ocpp_connector_status"`
	ConnectorStatusSequence int64     `gorm:"type:bigint;not null" json:"connector_status_sequence"`
	ObservedAt              time.Time `gorm:"type:timestamptz;not null" json:"observed_at"`
	UpdatedAt               time.Time `gorm:"not null" json:"updated_at"`
}

func (HALConnectorRuntime) TableName() string {
	return "hal_connector_runtime"
}

// ChargerConnectionHistory is one real change of a charger's HAL connection
// state (migration 000107). Written only by the HAL fact projection.
type ChargerConnectionHistory struct {
	ID                   int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	CPOID                uuid.UUID `gorm:"type:uuid;not null" json:"cpo_id"`
	ChargerID            uuid.UUID `gorm:"type:uuid;not null" json:"charger_id"`
	ConnectionState      string    `gorm:"type:varchar(16);not null" json:"connection_state"`
	ConnectionGeneration int64     `gorm:"type:bigint;not null" json:"connection_generation"`
	ConnectionSequence   int64     `gorm:"type:bigint;not null" json:"connection_sequence"`
	// ReplacedOpenConnection: this connection took over from one of the same
	// charger that was still open (migration 000117).
	ReplacedOpenConnection bool      `gorm:"not null" json:"replaced_open_connection"`
	ObservedAt             time.Time `gorm:"type:timestamptz;not null" json:"observed_at"`
	RecordedAt             time.Time `gorm:"type:timestamptz;not null" json:"recorded_at"`
}

func (ChargerConnectionHistory) TableName() string {
	return "charger_connection_history"
}

// ConnectorStatusHistory is one real change of a connector's OCPP status
// (migration 000107). Written only by the HAL fact projection.
type ConnectorStatusHistory struct {
	ID                  int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	CPOID               uuid.UUID `gorm:"type:uuid;not null" json:"cpo_id"`
	ChargerID           uuid.UUID `gorm:"type:uuid;not null" json:"charger_id"`
	ConnectorID         uuid.UUID `gorm:"type:uuid;not null" json:"connector_id"`
	OCPPConnectorStatus string    `gorm:"type:varchar(32);not null" json:"ocpp_connector_status"`
	StatusSequence      int64     `gorm:"type:bigint;not null" json:"status_sequence"`
	ObservedAt          time.Time `gorm:"type:timestamptz;not null" json:"observed_at"`
	RecordedAt          time.Time `gorm:"type:timestamptz;not null" json:"recorded_at"`
}

func (ConnectorStatusHistory) TableName() string {
	return "connector_status_history"
}

type WalletTransaction struct {
	ID              uuid.UUID        `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID           uuid.UUID        `gorm:"type:uuid;not null;index" json:"cpo_id"`
	WalletID        uuid.UUID        `gorm:"type:uuid;not null;index" json:"wallet_id"`
	Wallet          Wallet           `gorm:"foreignKey:WalletID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"wallet,omitempty"`
	SessionID       *uuid.UUID       `gorm:"type:uuid;index" json:"session_id,omitempty"`
	Session         *ChargingSession `gorm:"foreignKey:SessionID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"session,omitempty"`
	RechargeOrderID *uuid.UUID       `gorm:"type:uuid;index" json:"recharge_order_id,omitempty"`
	// RoamingBookingID: a CoW van booking's debit (000105).
	RoamingBookingID *uuid.UUID `gorm:"type:uuid" json:"roaming_booking_id,omitempty"`
	// WalletAdjustmentID: an office credit or correction (000110).
	WalletAdjustmentID *uuid.UUID                      `gorm:"type:uuid" json:"wallet_adjustment_id,omitempty"`
	RechargeOrder      *WalletRechargeOrder            `gorm:"foreignKey:RechargeOrderID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"recharge_order,omitempty"`
	Amount             decimal.Decimal                 `gorm:"type:numeric(14,2);not null" json:"amount"`
	TransactionType    constants.WalletTransactionType `gorm:"type:varchar(20);not null" json:"transaction_type"`
	Description        string                          `gorm:"type:varchar(255);not null;default:''" json:"description"`
	IdempotencyKey     *string                         `gorm:"type:varchar(100)" json:"idempotency_key,omitempty"`
	Status             constants.FinancialStatus       `gorm:"type:varchar(20);not null;default:'PENDING'" json:"status"`
	CreatedAt          time.Time                       `gorm:"not null" json:"created_at"`
	UpdatedAt          time.Time                       `gorm:"not null" json:"updated_at"`
}

type Payment struct {
	ID                  uuid.UUID                 `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID               uuid.UUID                 `gorm:"type:uuid;not null;index" json:"cpo_id"`
	SessionID           uuid.UUID                 `gorm:"type:uuid;not null;uniqueIndex" json:"session_id"`
	Session             ChargingSession           `gorm:"foreignKey:SessionID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"session,omitempty"`
	WalletTransactionID uuid.UUID                 `gorm:"type:uuid;not null;uniqueIndex" json:"wallet_transaction_id"`
	WalletTransaction   WalletTransaction         `gorm:"foreignKey:WalletTransactionID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"wallet_transaction,omitempty"`
	Amount              decimal.Decimal           `gorm:"type:numeric(14,2);not null" json:"amount"`
	PaymentMethod       string                    `gorm:"type:varchar(20);not null;default:'WALLET'" json:"payment_method"`
	Status              constants.FinancialStatus `gorm:"type:varchar(20);not null;default:'PENDING'" json:"status"`
	CreatedAt           time.Time                 `gorm:"not null" json:"created_at"`
	UpdatedAt           time.Time                 `gorm:"not null" json:"updated_at"`
}

type AuditLog struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CPOID     *uuid.UUID `gorm:"type:uuid;index" json:"cpo_id,omitempty"`
	UserID    *uuid.UUID `gorm:"type:uuid;index" json:"user_id,omitempty"`
	Action    string     `gorm:"type:varchar(100);not null" json:"action"`
	Entity    string     `gorm:"type:varchar(100);not null" json:"entity"`
	EntityID  *uuid.UUID `gorm:"type:uuid" json:"entity_id,omitempty"`
	Details   JSONB      `gorm:"type:jsonb;not null;default:'{}'" json:"details"`
	CreatedAt time.Time  `gorm:"not null" json:"created_at"`
}
