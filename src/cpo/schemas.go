package cpo

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/constants"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletsite"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// NullablePatchField preserves the difference between an omitted PATCH field,
// an explicit JSON null, and a concrete JSON value. It is deliberately used
// only where clearing a nullable tariff field is a supported operation.
type NullablePatchField[T any] struct {
	present bool
	value   *T
}

func (field *NullablePatchField[T]) UnmarshalJSON(data []byte) error {
	field.present = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		field.value = nil
		return nil
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	field.value = &value
	return nil
}

func (field NullablePatchField[T]) Present() bool { return field.present }

func (field NullablePatchField[T]) Value() *T { return field.value }

func PatchValue[T any](value T) NullablePatchField[T] {
	return NullablePatchField[T]{present: true, value: &value}
}

func PatchNull[T any]() NullablePatchField[T] {
	return NullablePatchField[T]{present: true}
}

type CreateRequest struct {
	Slug         string                   `json:"slug"`
	BusinessName string                   `json:"business_name"`
	CompanyType  constants.CPOCompanyType `json:"company_type"`
	GSTIN        string                   `json:"gstin"`
	Address      string                   `json:"address"`
	City         string                   `json:"city"`
	State        constants.IndianState    `json:"state"`
	Pincode      string                   `json:"pincode"`
	Admin        InitialAdminRequest      `json:"admin"`
}

type InitialAdminRequest struct {
	Email    string `json:"email"`
	FullName string `json:"full_name"`
}

type SetAppIDRequest struct {
	AppID string `json:"app_id"`
}

type UpdateProfileRequest struct {
	BusinessName string                   `json:"business_name"`
	CompanyType  constants.CPOCompanyType `json:"company_type"`
	GSTIN        string                   `json:"gstin"`
	Address      string                   `json:"address"`
	City         string                   `json:"city"`
	State        constants.IndianState    `json:"state"`
	Pincode      string                   `json:"pincode"`
}

type LifecycleRequest struct {
	Reason string `json:"reason"`
}

type PrimaryAdminRequest struct {
	Email    string `json:"email"`
	FullName string `json:"full_name"`
	Reason   string `json:"reason"`
}

type ReasonRequest struct {
	Reason string `json:"reason"`
}

type ListQuery struct {
	Search   string
	Status   *constants.CPOStatus
	AppMode  *constants.CPOAppIDMode
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int
}

type SlugAvailabilityResponse struct {
	Slug      string `json:"slug"`
	Available bool   `json:"available"`
}

type View struct {
	ID                    uuid.UUID                `json:"id"`
	Slug                  string                   `json:"slug"`
	BusinessName          string                   `json:"business_name"`
	CompanyType           constants.CPOCompanyType `json:"company_type"`
	GSTIN                 string                   `json:"gstin"`
	Address               string                   `json:"address"`
	City                  string                   `json:"city"`
	State                 constants.IndianState    `json:"state"`
	Pincode               string                   `json:"pincode"`
	Status                constants.CPOStatus      `json:"status"`
	StatusReason          string                   `json:"status_reason"`
	StatusChangedAt       time.Time                `json:"status_changed_at"`
	StatusChangedByUserID *uuid.UUID               `json:"status_changed_by_user_id,omitempty"`
	AppID                 string                   `json:"app_id"`
	AppIDMode             constants.CPOAppIDMode   `json:"app_id_mode"`
	AppIDUpdatedAt        time.Time                `json:"app_id_updated_at"`
	CreatedAt             time.Time                `json:"created_at"`
	UpdatedAt             time.Time                `json:"updated_at"`
}

type InitialAdminView struct {
	UserID          uuid.UUID         `json:"user_id"`
	Email           string            `json:"email"`
	FullName        string            `json:"full_name"`
	Role            constants.CPORole `json:"role"`
	IdentityCreated bool              `json:"identity_created"`
}

type PrimaryAdminView struct {
	UserID                   uuid.UUID                  `json:"user_id"`
	Email                    string                     `json:"email"`
	FullName                 string                     `json:"full_name"`
	Role                     constants.CPORole          `json:"role"`
	MembershipStatus         constants.MembershipStatus `json:"membership_status"`
	IdentityActive           bool                       `json:"identity_active"`
	IdentityVerified         bool                       `json:"identity_verified"`
	MustChangePassword       bool                       `json:"must_change_password"`
	LastLoginAt              *time.Time                 `json:"last_login_at,omitempty"`
	LatestOnboardingDelivery *OnboardingDeliveryView    `json:"latest_onboarding_delivery,omitempty"`
}

type OnboardingDeliveryView struct {
	JobID     uuid.UUID                  `json:"job_id"`
	Template  string                     `json:"template"`
	Status    constants.MailOutboxStatus `json:"status"`
	Attempts  int                        `json:"attempts"`
	SentAt    *time.Time                 `json:"sent_at,omitempty"`
	CreatedAt time.Time                  `json:"created_at"`
	UpdatedAt time.Time                  `json:"updated_at"`
}

type CreateResponse struct {
	CPO   View             `json:"cpo"`
	Admin InitialAdminView `json:"admin"`
}

type ListResponse struct {
	CPOs         []View     `json:"cpos"`
	NextBefore   *time.Time `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID `json:"next_before_id,omitempty"`
	HasMore      bool       `json:"has_more"`
}

type AnalyticsResponse struct {
	TotalChargers   int64           `json:"total_chargers"`
	TotalConnectors int64           `json:"total_connectors"`
	TotalRevenue    decimal.Decimal `json:"total_revenue"`
	TotalUsage      decimal.Decimal `json:"total_usage"`
	TotalSessions   int64           `json:"total_sessions"`
}

type SessionRevocationResponse struct {
	RevokedSessions      int64 `json:"revoked_sessions"`
	RevokedRefreshTokens int64 `json:"revoked_refresh_tokens"`
}

type UpdateAdminProfileRequest struct {
	FullName *string `json:"full_name,omitempty"`
	Phone    *string `json:"phone,omitempty"`
}

type AdminProfileView struct {
	UserID     uuid.UUID         `json:"user_id"`
	CPOID      uuid.UUID         `json:"cpo_id"`
	Email      string            `json:"email"`
	FullName   string            `json:"full_name"`
	Phone      *string           `json:"phone,omitempty"`
	Role       constants.CPORole `json:"role"`
	IsVerified bool              `json:"is_verified"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

type CPOUserView struct {
	ID               uuid.UUID                   `json:"id"`
	CPOID            uuid.UUID                   `json:"cpo_id"`
	Email            string                      `json:"email"`
	FullName         string                      `json:"full_name"`
	Phone            *string                     `json:"phone,omitempty"`
	IsActive         bool                        `json:"is_active"`
	IsVerified       bool                        `json:"is_verified"`
	Role             *constants.CPORole          `json:"role,omitempty"`
	MembershipStatus *constants.MembershipStatus `json:"membership_status,omitempty"`
	CreatedAt        time.Time                   `json:"created_at"`
	UpdatedAt        time.Time                   `json:"updated_at"`
}

type MembershipPermissionOverrideRequest struct {
	Permission string `json:"permission"`
	Effect     string `json:"effect"`
}

type MembershipPermissionOverrideView struct {
	Permission string `json:"permission"`
	Effect     string `json:"effect"`
}

type StaffView struct {
	MembershipID     uuid.UUID                          `json:"membership_id"`
	User             CPOUserView                        `json:"user"`
	IsPrimaryAdmin   bool                               `json:"is_primary_admin"`
	MembershipStatus constants.MembershipStatus         `json:"membership_status"`
	RoleDefaults     []string                           `json:"role_defaults"`
	Overrides        []MembershipPermissionOverrideView `json:"overrides"`
	Effective        []string                           `json:"effective_permissions"`
}

type StaffListResponse struct {
	Staff []StaffView `json:"staff"`
}

type CreateStaffRequest struct {
	Email     string                                `json:"email"`
	FullName  string                                `json:"full_name"`
	Role      constants.CPORole                     `json:"role"`
	Overrides []MembershipPermissionOverrideRequest `json:"overrides"`
}

type UpdateStaffRequest struct {
	Role      *constants.CPORole                     `json:"role,omitempty"`
	Overrides *[]MembershipPermissionOverrideRequest `json:"overrides,omitempty"`
}

type StaffLifecycleRequest struct {
	Reason string `json:"reason"`
}

type PermissionCatalogResponse struct {
	Permissions []PermissionDefinitionView `json:"permissions"`
}

type CPOAccessMeResponse struct {
	MembershipID     uuid.UUID                  `json:"membership_id"`
	Role             constants.CPORole          `json:"role"`
	MembershipStatus constants.MembershipStatus `json:"membership_status"`
	IsPrimaryAdmin   bool                       `json:"is_primary_admin"`
	RoleDefaults     []string                   `json:"role_defaults"`
	Allow            []string                   `json:"allow"`
	Deny             []string                   `json:"deny"`
	Effective        []string                   `json:"effective"`
}

type PermissionDefinitionView struct {
	Key         string `json:"key"`
	Module      string `json:"module"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// OrganizationView is the tenant-safe, read-only projection of the CPO record.
// It intentionally omits platform actor IDs and the privileged lifecycle reason.
type OrganizationView struct {
	ID              uuid.UUID                `json:"id"`
	Slug            string                   `json:"slug"`
	BusinessName    string                   `json:"business_name"`
	CompanyType     constants.CPOCompanyType `json:"company_type"`
	GSTIN           string                   `json:"gstin"`
	Address         string                   `json:"address"`
	City            string                   `json:"city"`
	State           constants.IndianState    `json:"state"`
	Pincode         string                   `json:"pincode"`
	Status          constants.CPOStatus      `json:"status"`
	StatusChangedAt time.Time                `json:"status_changed_at"`
	AppID           string                   `json:"app_id"`
	AppIDMode       constants.CPOAppIDMode   `json:"app_id_mode"`
	AppIDUpdatedAt  time.Time                `json:"app_id_updated_at"`
	CreatedAt       time.Time                `json:"created_at"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

type CreateChargerRequest struct {
	HubID               *uuid.UUID               `json:"hub_id,omitempty"`
	Vendor              string                   `json:"vendor,omitempty"`
	Model               string                   `json:"model,omitempty"`
	SerialNumber        string                   `json:"serial_number"`
	MaxPowerKW          float64                  `json:"max_power_kw"`
	ChargerName         string                   `json:"charger_name"`
	ChargerHostName     string                   `json:"charger_host_name"`
	ChargerHostPhoneNo  string                   `json:"charger_host_phone_no"`
	ChargerType         string                   `json:"charger_type"`
	Segment             string                   `json:"segment"`
	SubSegment          string                   `json:"sub_segment"`
	ChargerUseType      string                   `json:"charger_use_type"`
	NumberOfConnectors  int                      `json:"number_of_connectors"`
	Parking             string                   `json:"parking"`
	Protocol            string                   `json:"protocol"`
	TwentyFourSevenOpen bool                     `json:"twenty_four_seven_open_status"`
	Connectors          []CreateConnectorRequest `json:"connectors"`
	// UsageScope is ANY (default), HUB_ONLY or COW_ONLY.
	UsageScope string `json:"usage_scope,omitempty"`
}

type CreateConnectorRequest struct {
	ConnectorNumber        int     `json:"connector_number"`
	ConnectorType          string  `json:"connector_type"`
	ConnectorTotalCapacity float64 `json:"connector_total_capacity"`
}

type UpdateChargerRequest struct {
	HubID               *uuid.UUID                `json:"hub_id,omitempty"`
	Vendor              *string                   `json:"vendor,omitempty"`
	Model               *string                   `json:"model,omitempty"`
	SerialNumber        *string                   `json:"serial_number,omitempty"`
	MaxPowerKW          *float64                  `json:"max_power_kw,omitempty"`
	ChargerName         *string                   `json:"charger_name,omitempty"`
	ChargerHostName     *string                   `json:"charger_host_name,omitempty"`
	ChargerHostPhoneNo  *string                   `json:"charger_host_phone_no,omitempty"`
	ChargerType         *string                   `json:"charger_type,omitempty"`
	Segment             *string                   `json:"segment,omitempty"`
	SubSegment          *string                   `json:"sub_segment,omitempty"`
	ChargerUseType      *string                   `json:"charger_use_type,omitempty"`
	NumberOfConnectors  *int                      `json:"number_of_connectors,omitempty"`
	Parking             *string                   `json:"parking,omitempty"`
	Protocol            *string                   `json:"protocol,omitempty"`
	TwentyFourSevenOpen *bool                     `json:"twenty_four_seven_open_status,omitempty"`
	Connectors          *[]UpdateConnectorRequest `json:"connectors,omitempty"`
	// UsageScope changes the tag; it must fit where the charger is now.
	UsageScope *string `json:"usage_scope,omitempty"`
}

type UpdateConnectorRequest struct {
	ID                     uuid.UUID `json:"id"`
	ConnectorNumber        *int      `json:"connector_number,omitempty"`
	ConnectorType          *string   `json:"connector_type,omitempty"`
	ConnectorTotalCapacity *float64  `json:"connector_total_capacity,omitempty"`
}

type ChargerView struct {
	ID                      uuid.UUID               `json:"id"`
	CPOID                   uuid.UUID               `json:"cpo_id"`
	HubID                   *uuid.UUID              `json:"hub_id,omitempty"`
	HubName                 *string                 `json:"hub_name,omitempty"`
	ZoneID                  *uuid.UUID              `json:"zone_id,omitempty"`
	ZoneName                *string                 `json:"zone_name,omitempty"`
	ChargerID               string                  `json:"charger_id"`
	OCPPIdentity            string                  `json:"ocpp_identity"`
	Vendor                  *string                 `json:"vendor,omitempty"`
	Model                   *string                 `json:"model,omitempty"`
	SerialNumber            string                  `json:"serial_number"`
	MaxPowerKW              float64                 `json:"max_power_kw"`
	CustomerVisibility      bool                    `json:"customer_visibility"`
	Status                  constants.ChargerStatus `json:"status"`
	OCPPVersion             string                  `json:"ocpp_version"`
	LastSeenAt              *time.Time              `json:"last_seen_at,omitempty"`
	ChargerName             string                  `json:"charger_name"`
	ChargerHostName         string                  `json:"charger_host_name"`
	ChargerHostPhoneNo      string                  `json:"charger_host_phone_no"`
	ChargerType             string                  `json:"charger_type"`
	Segment                 string                  `json:"segment"`
	SubSegment              string                  `json:"sub_segment"`
	ChargerImage            string                  `json:"charger_image"`
	ChargerUseType          string                  `json:"charger_use_type"`
	NumberOfConnectors      int                     `json:"number_of_connectors"`
	Parking                 string                  `json:"parking"`
	Protocol                string                  `json:"protocol"`
	TwentyFourSevenOpen     bool                    `json:"twenty_four_seven_open_status"`
	Connectors              []ConnectorView         `json:"connectors"`
	ChargerConnectionURLWS  string                  `json:"charger_connection_url_ws"`
	ChargerConnectionURLWSS string                  `json:"charger_connection_url_wss"`
	Assigned                bool                    `json:"assigned"`
	UsageScope              string                  `json:"usage_scope"`
	DeploymentMode          string                  `json:"deployment_mode"`
	CreatedAt               time.Time               `json:"created_at"`
	UpdatedAt               time.Time               `json:"updated_at"`
	AverageRating           *float64                `json:"average_rating,omitempty"`
	RatingCount             int64                   `json:"rating_count"`
}

type ChargerResponse struct {
	ChargerView
	Email string                 `json:"email,omitempty"`
	Live  *liveops.ChargerDetail `json:"live,omitempty"`
}

type TenantListQuery struct {
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int
	Search   string
}

type ChargerListResponse struct {
	Chargers        []ChargerResponse `json:"chargers"`
	NextBefore      *time.Time        `json:"next_before,omitempty"`
	NextBeforeID    *uuid.UUID        `json:"next_before_id,omitempty"`
	HasMore         bool              `json:"has_more"`
	NextCursorValue *string           `json:"next_cursor_value,omitempty"`
	NextCursorID    *uuid.UUID        `json:"next_cursor_id,omitempty"`
}

type ConnectorView struct {
	ID                     uuid.UUID               `json:"id"`
	CPOID                  uuid.UUID               `json:"cpo_id"`
	ChargerID              uuid.UUID               `json:"charger_id"`
	ConnectorNumber        int                     `json:"connector_number"`
	ConnectorType          string                  `json:"connector_type"`
	ConnectorTotalCapacity float64                 `json:"connector_total_capacity"`
	Status                 constants.ChargerStatus `json:"status"`
	CreatedAt              time.Time               `json:"created_at"`
	UpdatedAt              time.Time               `json:"updated_at"`
}

type CreateHubRequest struct {
	Name            string                `json:"name"`
	Address         string                `json:"address"`
	State           constants.IndianState `json:"state"`
	Latitude        *float64              `json:"latitude"`
	Longitude       *float64              `json:"longitude"`
	Open24Hours     *bool                 `json:"open_24_hours,omitempty"`
	SanctionLoad    *float64              `json:"sanction_load,omitempty"`
	CustomerVisible *bool                 `json:"customer_visible,omitempty"`
	ChargerIDs      []uuid.UUID           `json:"charger_ids,omitempty"`
}

type UpdateHubRequest struct {
	Name            *string                `json:"name,omitempty"`
	Address         *string                `json:"address,omitempty"`
	State           *constants.IndianState `json:"state,omitempty"`
	Latitude        *float64               `json:"latitude,omitempty"`
	Longitude       *float64               `json:"longitude,omitempty"`
	Open24Hours     *bool                  `json:"open_24_hours,omitempty"`
	SanctionLoad    *float64               `json:"sanction_load,omitempty"`
	CustomerVisible *bool                  `json:"customer_visible,omitempty"`
}

type AssignChargerRequest struct {
	ChargerID uuid.UUID `json:"charger_id"`
}

type AssignGSTToHubRequest struct {
	GSTID uuid.UUID `json:"gst_id"`
}

type HubView struct {
	ID              uuid.UUID             `json:"id"`
	CPOID           uuid.UUID             `json:"cpo_id"`
	Name            string                `json:"name"`
	Address         string                `json:"address"`
	State           constants.IndianState `json:"state"`
	Latitude        float64               `json:"latitude"`
	Longitude       float64               `json:"longitude"`
	Open24Hours     bool                  `json:"open_24_hours"`
	SanctionLoad    float64               `json:"sanction_load"`
	CustomerVisible bool                  `json:"customer_visible"`
	GSTID           *uuid.UUID            `json:"gst_id,omitempty"`
	CreatedAt       time.Time             `json:"created_at"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

type HubListResponse struct {
	Hubs         []HubView  `json:"hubs"`
	NextBefore   *time.Time `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID `json:"next_before_id,omitempty"`
	HasMore      bool       `json:"has_more"`
}

// HubResponse represents the detailed view of a hub, including a paginated list of its chargers.
type HubResponse struct {
	ID              uuid.UUID             `json:"id"`
	CPOID           uuid.UUID             `json:"cpo_id"`
	Name            string                `json:"name"`
	Address         string                `json:"address"`
	State           constants.IndianState `json:"state"`
	Latitude        float64               `json:"latitude"`
	Longitude       float64               `json:"longitude"`
	Open24Hours     bool                  `json:"open_24_hours"`
	SanctionLoad    float64               `json:"sanction_load"`
	CustomerVisible bool                  `json:"customer_visible"`
	GSTID           *uuid.UUID            `json:"gst_id,omitempty"`
	Chargers        *ChargerListResponse  `json:"chargers,omitempty"`
	CreatedAt       time.Time             `json:"created_at"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

// CPOAdminCustomerView is the CPO administrator's view of a customer account.
type CPOAdminCustomerView struct {
	ID                uuid.UUID                `json:"id"`
	CPOID             uuid.UUID                `json:"cpo_id"`
	Email             string                   `json:"email"`
	FullName          string                   `json:"full_name"`
	Phone             *string                  `json:"phone,omitempty"`
	Status            constants.CustomerStatus `json:"status"`
	IsVerified        bool                     `json:"is_verified"`
	LastLoginAt       *time.Time               `json:"last_login_at,omitempty"`
	UsergroupAssigned bool                     `json:"usergroup_assigned"`
	TotalUsage        decimal.Decimal          `json:"total_usage_kwh"`
	NoOfSessions      int64                    `json:"session_count,omitempty"`
	DriverWallet      decimal.Decimal          `json:"wallet_balance,omitempty"`

	// NEW: usage-only wallet transactions (session-bound debits)
	UsageWalletTransactions []WalletTransactionView `json:"usage_wallet_transactions,omitempty"`

	// The current block (status BLOCKED only): the internal reason, when and
	// by which staff member. DeletedAt is set when status is DELETED.
	BlockedReason   *string    `json:"blocked_reason,omitempty"`
	BlockedAt       *time.Time `json:"blocked_at,omitempty"`
	BlockedByUserID *uuid.UUID `json:"blocked_by_user_id,omitempty"`
	DeletedAt       *time.Time `json:"deleted_at,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CPOAdminCustomerListQuery defines the query parameters for listing customers.
type CPOAdminCustomerListQuery struct {
	Search   string
	Status   *constants.CustomerStatus
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int
}

// CPOAdminCustomerDetailQuery carries optional filters for the single-customer
// detail endpoint. It is intentionally separate from the list query.
type CPOAdminCustomerDetailQuery struct {
	// UsageTransactionLimit caps how many usage wallet transactions are
	// embedded in the customer detail response. Zero means use a default.
	UsageTransactionLimit int
}

// CPOAdminCustomerListResponse is the paginated list of customer views.
type CPOAdminCustomerListResponse struct {
	Customers    []CPOAdminCustomerView `json:"customers"`
	NextBefore   *time.Time             `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID             `json:"next_before_id,omitempty"`
	HasMore      bool                   `json:"has_more"`
}

type CreateTariffRequest struct {
	// Scope is derived only from the nested resource route. These internal
	// fields let the service carry that trusted target through its transaction;
	// they are intentionally not accepted from JSON clients.
	HubID         *uuid.UUID            `json:"-"`
	ChargerID     *uuid.UUID            `json:"-"`
	UserGroupID   *uuid.UUID            `json:"-"`
	PricePerUnit  decimal.Decimal       `json:"price_per_unit"`
	IdleFeePerMin decimal.Decimal       `json:"idle_fee_per_min"`
	Currency      string                `json:"currency"`
	IsActive      *bool                 `json:"is_active,omitempty"`
	StartDate     *time.Time            `json:"start_date,omitempty"`
	EndDate       *time.Time            `json:"end_date,omitempty"`
	TariffType    *constants.TariffType `json:"tariff_type,omitempty"`
	PriceType     *constants.PriceType  `json:"price_type,omitempty"`
	Units         *constants.Unit       `json:"units,omitempty"`
}

type UpdateTariffRequest struct {
	PricePerUnit  *decimal.Decimal                   `json:"price_per_unit,omitempty"`
	IdleFeePerMin *decimal.Decimal                   `json:"idle_fee_per_min,omitempty"`
	Currency      *string                            `json:"currency,omitempty"`
	IsActive      *bool                              `json:"is_active,omitempty"`
	StartDate     NullablePatchField[time.Time]      `json:"start_date,omitempty"`
	EndDate       NullablePatchField[time.Time]      `json:"end_date,omitempty"`
	TariffType    *constants.TariffType              `json:"tariff_type,omitempty"`
	PriceType     *constants.PriceType               `json:"price_type,omitempty"`
	Units         NullablePatchField[constants.Unit] `json:"units,omitempty"`
}

type TariffView struct {
	ID            uuid.UUID                      `json:"id"`
	CPOID         uuid.UUID                      `json:"cpo_id"`
	AssignedTo    constants.TariffAssignmentType `json:"assigned_to"`
	HubID         *uuid.UUID                     `json:"hub_id,omitempty"`
	ChargerID     *uuid.UUID                     `json:"charger_id,omitempty"`
	UserGroupID   *uuid.UUID                     `json:"user_group_id,omitempty"`
	PricePerUnit  decimal.Decimal                `json:"price_per_unit"`
	IdleFeePerMin decimal.Decimal                `json:"idle_fee_per_min"`
	Currency      string                         `json:"currency"`
	IsActive      bool                           `json:"is_active"`
	StartDate     *time.Time                     `json:"start_date,omitempty"`
	EndDate       *time.Time                     `json:"end_date,omitempty"`
	TariffType    *constants.TariffType          `json:"tariff_type,omitempty"`
	PriceType     *constants.PriceType           `json:"price_type,omitempty"`
	Units         *constants.Unit                `json:"units,omitempty"`
	CreatedAt     time.Time                      `json:"created_at"`
	UpdatedAt     time.Time                      `json:"updated_at"`
}

type TariffListResponse struct {
	Tariffs      []TariffView `json:"tariffs"`
	NextBefore   *time.Time   `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID   `json:"next_before_id,omitempty"`
	HasMore      bool         `json:"has_more"`
}

type CreateGSTRequest struct {
	Name     string                `json:"name"`
	State    constants.IndianState `json:"state"`
	SGSTRate *decimal.Decimal      `json:"sgst_rate"`
	CGSTRate *decimal.Decimal      `json:"cgst_rate"`
	IGSTRate *decimal.Decimal      `json:"igst_rate"`
	IsActive *bool                 `json:"is_active,omitempty"`
}

type UpdateGSTRequest struct {
	Name     *string                `json:"name,omitempty"`
	State    *constants.IndianState `json:"state,omitempty"` // ✅ correct type
	SGSTRate *decimal.Decimal       `json:"sgst_rate,omitempty"`
	CGSTRate *decimal.Decimal       `json:"cgst_rate,omitempty"`
	IGSTRate *decimal.Decimal       `json:"igst_rate,omitempty"`
	IsActive *bool                  `json:"is_active,omitempty"`
}

type GSTView struct {
	ID        uuid.UUID             `json:"id"`
	CPOID     uuid.UUID             `json:"cpo_id"`
	Name      string                `json:"name"`
	State     constants.IndianState `json:"state"`
	SGSTRate  *decimal.Decimal      `json:"sgst_rate,omitempty"`
	CGSTRate  *decimal.Decimal      `json:"cgst_rate,omitempty"`
	IGSTRate  *decimal.Decimal      `json:"igst_rate,omitempty"`
	IsActive  bool                  `json:"is_active"`
	CreatedAt time.Time             `json:"created_at"`
	UpdatedAt time.Time             `json:"updated_at"`
}

type GSTListResponse struct {
	GSTs         []GSTView  `json:"gsts"`
	NextBefore   *time.Time `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID `json:"next_before_id,omitempty"`
	HasMore      bool       `json:"has_more"`
}

type CreateUserGroupRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	IsActive    *bool  `json:"is_active,omitempty"`
}

type UpdateUserGroupRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	IsActive    *bool   `json:"is_active,omitempty"`
}

type AddMemberToUserGroupRequest struct {
	CustomerID uuid.UUID `json:"customer_id"`
}

type UserGroupView struct {
	ID          uuid.UUID              `json:"id"`
	CPOID       uuid.UUID              `json:"cpo_id"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	IsActive    bool                   `json:"is_active"`
	Members     []CPOAdminCustomerView `json:"members,omitempty"`
	CreatedAt   time.Time              `json:"created_at"`
	UpdatedAt   time.Time              `json:"updated_at"`
}

type UserGroupListResponse struct {
	UserGroups   []UserGroupView `json:"user_groups"`
	NextBefore   *time.Time      `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID      `json:"next_before_id,omitempty"`
	HasMore      bool            `json:"has_more"`
}

type CPOSubscriptionPlanView struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	Currency        string `json:"currency"`
	PriceMinor      int64  `json:"price_minor"`
	BillingInterval string `json:"billing_interval"`
	IntervalCount   int    `json:"interval_count"`
	TrialDays       int    `json:"trial_days"`
}

type CPOSubscriptionView struct {
	ID                    uuid.UUID               `json:"id"`
	Status                string                  `json:"status"`
	StartsAt              time.Time               `json:"starts_at"`
	TrialEndsAt           *time.Time              `json:"trial_ends_at,omitempty"`
	CurrentPeriodStartsAt time.Time               `json:"current_period_starts_at"`
	CurrentPeriodEndsAt   time.Time               `json:"current_period_ends_at"`
	CancelAtPeriodEnd     bool                    `json:"cancel_at_period_end"`
	CancelledAt           *time.Time              `json:"cancelled_at,omitempty"`
	EndedAt               *time.Time              `json:"ended_at,omitempty"`
	Plan                  CPOSubscriptionPlanView `json:"plan"`
}

type UpdateChargerStatusRequest struct {
	Status       constants.ChargerStatus `json:"status"`
	OCPPIdentity string                  `json:"ocpp_identity,omitempty"`
}

type UpdateHubCustomerVisibilityRequest struct {
	CustomerVisible bool `json:"customer_visible"`
}

type ChargerStatusResponse struct {
	ChargerID    uuid.UUID               `json:"charger_id"`
	OCPPIdentity string                  `json:"ocpp_identity"`
	Status       constants.ChargerStatus `json:"status"`
}

type SettingsView struct {
	InvoiceLogo                *string `json:"invoice_logo,omitempty"`
	InvoiceNote                *string `json:"invoice_note,omitempty"`
	WalletMinBalance           int     `json:"wallet_min_balance"`
	WalletBufferMinBalance     int     `json:"wallet_buffer_min_balance"`
	StuckSessionTimeoutMinutes int     `json:"stuck_session_timeout_minutes"`
}

type OperationalChargerResponse struct {
	Charger ChargerResponse       `json:"charger"`
	Live    liveops.ChargerDetail `json:"live"`
}

type FleetOperationsResponse struct {
	Fleet liveops.FleetState `json:"fleet"`
}

type LiveChargingSessionListQuery struct {
	AfterStartedAt *time.Time
	AfterID        *uuid.UUID
	Limit          int
	StopIgnored    *bool
}

// LiveChargingSessionView combines the canonical normal-session context that
// is already durable at start with committed live telemetry. The flat display
// fields remain backward-compatible; nested static views are the canonical
// representation shared by REST snapshots and full replacement SSE frames.
type LiveChargingSessionView struct {
	SessionID           uuid.UUID                    `json:"session_id"`
	OCPPTransactionID   int64                        `json:"ocpp_transaction_id"`
	Status              constants.SessionStatus      `json:"status"`
	StartedAt           time.Time                    `json:"started_at"`
	DurationSeconds     int64                        `json:"duration_seconds"`
	Customer            ChargingSessionCustomerView  `json:"customer"`
	Charger             ChargingSessionChargerView   `json:"charger"`
	Connector           ChargingSessionConnectorView `json:"connector"`
	InitialSoCPercent   *decimal.Decimal             `json:"initial_soc_percent,omitempty"`
	PricePerUnit        decimal.Decimal              `json:"price_per_unit"`
	Unit                *constants.Unit              `json:"unit,omitempty"`
	StartCriteria       *constants.ChargingLimitType `json:"start_criteria,omitempty"`
	RequestedLimitValue *decimal.Decimal             `json:"requested_limit_value,omitempty"`
	SGSTPercent         decimal.Decimal              `json:"sgst_percent"`
	CGSTPercent         decimal.Decimal              `json:"cgst_percent"`
	IGSTPercent         decimal.Decimal              `json:"igst_percent"`
	CreatedAt           time.Time                    `json:"created_at"`
	// Deprecated compatibility display fields. New CPO consumers should use the
	// nested customer, charger, and connector values above.
	CustomerName    string                          `json:"customer_name"`
	ChargerID       string                          `json:"charger_id"`
	ChargerName     string                          `json:"charger_name"`
	HubName         *string                         `json:"hub_name,omitempty"`
	ConnectorID     uuid.UUID                       `json:"connector_id"`
	ConnectorNumber int                             `json:"connector_number"`
	LatestMeterWh   *int64                          `json:"latest_meter_wh,omitempty"`
	ConsumedWh      *int64                          `json:"consumed_wh,omitempty"`
	MeterObservedAt *time.Time                      `json:"meter_observed_at,omitempty"`
	MeterFreshness  string                          `json:"meter_freshness"`
	SoCPercent      *decimal.Decimal                `json:"soc_percent,omitempty"`
	SoCObservedAt   *time.Time                      `json:"soc_observed_at,omitempty"`
	SoCFreshness    string                          `json:"soc_freshness"`
	StopIgnored     *ChargingSessionStopIgnoredView `json:"stop_ignored,omitempty"`
}

type LiveChargingSessionListResponse struct {
	Sessions           []LiveChargingSessionView `json:"sessions"`
	NextAfterStartedAt *time.Time                `json:"next_after_started_at,omitempty"`
	NextAfterID        *uuid.UUID                `json:"next_after_id,omitempty"`
	HasMore            bool                      `json:"has_more"`
	AsOf               time.Time                 `json:"as_of"`
}

// UpdateChargerCustomerVisibilityRequest defines the payload for updating
// a charger's customer visibility.
type UpdateChargerCustomerVisibilityRequest struct {
	CustomerVisible bool `json:"customer_visible"`
}

// type ChargingSessionCustomerView struct {
// 	Name  string `json:"name"`
// 	Email string `json:"email"`
// }

// type ChargingSessionChargerView struct {
// 	Name       string   `json:"name"`
// 	HubName    *string  `json:"hub_name,omitempty"`
// 	MaxPowerKW float64  `json:"max_power_kw"`
// 	Vendor     string   `json:"vendor"`
// 	Model      string   `json:"model"`
// }

// type ChargingSessionConnectorView struct {
// 	Number int `json:"number"`
// }

//	type ChargingSessionView struct {
//		ID            uuid.UUID                    `json:"id"`
//		TransactionID int64                        `json:"transaction_id"`
//		Customer      ChargingSessionCustomerView  `json:"customer"`
//		Charger       ChargingSessionChargerView   `json:"charger"`
//		Connector     ChargingSessionConnectorView `json:"connector"`
//		StartTime     time.Time                    `json:"start_time"`
//		EndTime       *time.Time                   `json:"end_time,omitempty"`
//		TotalKWh      decimal.Decimal              `json:"total_kwh"`
//		TotalAmount   decimal.Decimal              `json:"total_amount"`
//		Currency      string                       `json:"currency"`
//		Status        constants.SessionStatus      `json:"status"`
//		StopReason    *string                      `json:"stop_reason,omitempty"`
//		CreatedAt     time.Time                    `json:"created_at"`
//	}
type ChargingSessionCustomerView struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
	Phone *string   `json:"phone,omitempty"`
}

type ChargingSessionChargerView struct {
	ID           uuid.UUID  `json:"id"`
	ChargerID    string     `json:"charger_id"` // 6-character code (e.g., "a3kd81")
	OCPPIdentity string     `json:"ocpp_identity"`
	Name         string     `json:"name"`
	HubID        *uuid.UUID `json:"hub_id,omitempty"`
	HubName      *string    `json:"hub_name,omitempty"`
	HubAddress   *string    `json:"hub_address,omitempty"`
	MaxPowerKW   float64    `json:"max_power_kw"`
	Vendor       string     `json:"vendor"`
	Model        string     `json:"model"`
}

type ChargingSessionConnectorView struct {
	ID                     uuid.UUID `json:"id"`
	Number                 int       `json:"number"`
	ConnectorType          string    `json:"connector_type"`
	ConnectorTotalCapacity float64   `json:"connector_total_capacity"`
}

// ChargingSessionStopView preserves authoritative HAL/CMS stop provenance.
// It deliberately does not derive values from legacy stop_reason fields.
type ChargingSessionStopView struct {
	RequestedInitiator *string `json:"requested_initiator,omitempty"`
	RequestedReason    *string `json:"requested_reason,omitempty"`
	OCPPReason         *string `json:"ocpp_reason,omitempty"`
}

type ChargingSessionView struct {
	ID                    uuid.UUID                       `json:"id"`
	TransactionID         int64                           `json:"transaction_id"`
	Customer              ChargingSessionCustomerView     `json:"customer"`
	Charger               ChargingSessionChargerView      `json:"charger"`
	Connector             ChargingSessionConnectorView    `json:"connector"`
	StartTime             time.Time                       `json:"start_time"`
	EndTime               *time.Time                      `json:"end_time,omitempty"`
	TotalKWh              decimal.Decimal                 `json:"total_kwh"`
	TotalAmount           decimal.Decimal                 `json:"total_amount"`
	Currency              string                          `json:"currency"`
	Status                constants.SessionStatus         `json:"status"`
	StopReason            *string                         `json:"stop_reason,omitempty"`
	Stop                  *ChargingSessionStopView        `json:"stop,omitempty"`
	InitialSoCPercent     *decimal.Decimal                `json:"initial_soc_percent,omitempty"`
	FinalSoCPercent       *decimal.Decimal                `json:"final_soc_percent,omitempty"`
	SoCObservedAt         *time.Time                      `json:"soc_observed_at,omitempty"`
	PricePerUnit          decimal.Decimal                 `json:"price_per_unit"`
	Unit                  *constants.Unit                 `json:"unit,omitempty"`
	StartCriteria         *constants.ChargingLimitType    `json:"start_criteria,omitempty"`
	RequestedLimitValue   *decimal.Decimal                `json:"requested_limit_value,omitempty"`
	SGSTPercent           decimal.Decimal                 `json:"sgst_percent"`
	CGSTPercent           decimal.Decimal                 `json:"cgst_percent"`
	IGSTPercent           decimal.Decimal                 `json:"igst_percent"`
	CreatedAt             time.Time                       `json:"created_at"`
	StopIgnored           *ChargingSessionStopIgnoredView `json:"stop_ignored,omitempty"`
	Close                 *ChargingSessionCloseView       `json:"close,omitempty"`
	Invoice               invoice.CPOSummary              `json:"invoice"`
	DebitNotes            []invoice.NoteSummary           `json:"debit_notes,omitempty"`
	CreditNotes           []invoice.NoteSummary           `json:"credit_notes,omitempty"`
	ReportedMeterStopWh   *int64                          `json:"reported_meter_stop_wh,omitempty"`
	ReportedEndTime       *time.Time                      `json:"reported_end_time,omitempty"`
	BillLimitedReason     *string                         `json:"bill_limited_reason,omitempty"`
	BillLimitedAt         *time.Time                      `json:"bill_limited_at,omitempty"`
	CloseRequestedAt      *time.Time                      `json:"close_requested_at,omitempty"`
	CloseRequestReason    *string                         `json:"close_request_reason,omitempty"`
	CloseRequestDroppedAt *time.Time                      `json:"close_request_dropped_at,omitempty"`
	// Site says where the charge took place; absent when it was never recorded.
	Site *walletsite.Site `json:"site,omitempty"`
}

type ChargingSessionStopIgnoredView struct {
	IgnoredAt          time.Time `json:"ignored_at"`
	BilledUntil        time.Time `json:"billed_until"`
	BilledUntilMeterWh int64     `json:"billed_until_meter_wh"`
}

type CloseChargingSessionRequest struct {
	Reason string `json:"reason"`
}

type ChargingSessionCloseResult struct {
	SessionID        uuid.UUID               `json:"session_id"`
	Status           constants.SessionStatus `json:"status"`
	SettlementStatus string                  `json:"settlement_status"`
	ClosedBy         string                  `json:"closed_by"`
	ClosedAt         time.Time               `json:"closed_at"`
	CloseReason      string                  `json:"close_reason"`
	MeterStopWh      int64                   `json:"meter_stop_wh"`
	TotalKWh         string                  `json:"total_kwh"`
	TotalAmount      string                  `json:"total_amount"`
	Currency         string                  `json:"currency"`
}

type ChargingSessionCloseView struct {
	ClosedBy            string     `json:"closed_by"`
	ClosedAt            time.Time  `json:"closed_at"`
	CloseReason         *string    `json:"close_reason,omitempty"`
	ClosedByActorID     *uuid.UUID `json:"closed_by_actor_id,omitempty"`
	CloseTimeoutMinutes *int       `json:"close_timeout_minutes,omitempty"`
	LateStatus          *string    `json:"late_status,omitempty"`
	LateMeterStopWh     *int64     `json:"late_meter_stop_wh,omitempty"`
	LateCompletedAt     *time.Time `json:"late_completed_at,omitempty"`
	LateAmount          *string    `json:"late_amount,omitempty"`
}

type ChargingSessionListResponse struct {
	Sessions []ChargingSessionView `json:"sessions"`

	NextCursorValue *string    `json:"next_cursor_value,omitempty"`
	NextCursorID    *uuid.UUID `json:"next_cursor_id,omitempty"`
	// NextBefore and NextBeforeID retain the pre-filter cursor contract for
	// newest-first created-at traversal.
	NextBefore   *time.Time `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID `json:"next_before_id,omitempty"`
	// AsOf freezes open-session duration filters and ordering for a page chain.
	AsOf *time.Time `json:"as_of,omitempty"`

	HasMore   bool   `json:"has_more"`
	SortBy    string `json:"sort_by,omitempty"`
	SortOrder string `json:"sort_order,omitempty"`
}

// RecoverInvoiceDeliveryRequest makes the duplicate-delivery risk explicit.
// It is intentionally required even when the prior status was FAILED because
// an earlier SMTP outcome may be unknowable to an operator.
type RecoverInvoiceDeliveryRequest struct {
	ConfirmDuplicateDelivery bool `json:"confirm_duplicate_delivery"`
}

// ChargingSessionCursor is parsed at the HTTP boundary. Repository code never
// receives raw user cursor text, so malformed cursors remain invalid requests.
type ChargingSessionCursor struct {
	ID uuid.UUID

	Timestamp       *time.Time
	UsageKWh        *decimal.Decimal
	DurationSeconds *int64
	EndTimeIsNull   bool
}

type ChargingSessionListQuery struct {
	Limit int
	// Before/BeforeID is the historical newest-first created-at cursor. It is
	// intentionally separate from the generic sortable cursor.
	Before   *time.Time
	BeforeID *uuid.UUID

	Status     *constants.SessionStatus
	ChargerID  *uuid.UUID
	CustomerID *uuid.UUID
	// SiteKind keeps one kind of place: HUB, COW_FIXED or COW_ROAMING.
	SiteKind string

	SortBy    string
	SortOrder string

	Cursor *ChargingSessionCursor
	// AsOf is required to continue any duration-sensitive page chain because
	// open-session duration changes over time.
	AsOf *time.Time

	StartTimeFrom *time.Time
	StartTimeTo   *time.Time
	EndTimeFrom   *time.Time
	EndTimeTo     *time.Time
	CreatedAtFrom *time.Time
	CreatedAtTo   *time.Time

	TotalKWhGT  *decimal.Decimal
	TotalKWhLT  *decimal.Decimal
	TotalKWhMin *decimal.Decimal
	TotalKWhMax *decimal.Decimal

	TotalAmountGT  *decimal.Decimal
	TotalAmountLT  *decimal.Decimal
	TotalAmountMin *decimal.Decimal
	TotalAmountMax *decimal.Decimal

	DurationMin *int64
	DurationMax *int64

	Currency         *string
	StopReason       *string
	SettlementStatus *string
	ConnectorID      *uuid.UUID
	TariffID         *uuid.UUID
}

type ChargerTransactionView struct {
	// TransactionID is retained for compatibility and is the CMS session ID.
	// Explicit session/OCPP identities remove that historical ambiguity.
	TransactionID          string                    `json:"transaction_id"`
	SessionID              uuid.UUID                 `json:"session_id"`
	OCPPTransactionID      int64                     `json:"ocpp_transaction_id"`
	HALTransactionID       *uuid.UUID                `json:"hal_transaction_id,omitempty"`
	PaymentStatus          constants.FinancialStatus `json:"payment_status"`
	BilledAmount           decimal.Decimal           `json:"billed_amount"`
	ChargerID              string                    `json:"charger_id"`
	OCPPIdentity           string                    `json:"ocpp_identity"`
	ChargerName            string                    `json:"charger_name"`
	Duration               string                    `json:"duration"`
	HubID                  *uuid.UUID                `json:"hub_id,omitempty"`
	Hub                    string                    `json:"hub"`
	HubAddress             string                    `json:"hub_address"`
	ConnectorNumber        *int                      `json:"connector_number,omitempty"`
	ConnectorType          string                    `json:"connector_type"`
	Tariff                 decimal.Decimal           `json:"tariff"`
	UsageKWh               decimal.Decimal           `json:"usage_kwh"`
	Owner                  string                    `json:"owner"`
	HostDetails            HostDetailsView           `json:"host_details"`
	CustomerDetails        CustomerDetailsView       `json:"customer_details"`
	Timestamp              time.Time                 `json:"timestamp"`
	Reason                 *string                   `json:"reason,omitempty"`
	Stop                   *ChargingSessionStopView  `json:"stop,omitempty"`
	SessionStatus          constants.SessionStatus   `json:"session_status"`
	SettlementStatus       string                    `json:"settlement_status"`
	ReconciliationRequired bool                      `json:"reconciliation_required"`
	Invoice                invoice.CPOSummary        `json:"invoice"`
}

type HostDetailsView struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

type CustomerDetailsView struct {
	Name  string  `json:"name"`
	Email string  `json:"email"`
	Phone *string `json:"phone,omitempty"`
}

type ChargerTransactionListResponse struct {
	Transactions []ChargerTransactionView `json:"transactions"`
	NextBefore   *time.Time               `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID               `json:"next_before_id,omitempty"`
	HasMore      bool                     `json:"has_more"`
}

type ChargerTransactionListQuery struct {
	Before     *time.Time
	BeforeID   *uuid.UUID
	Limit      int
	ChargerID  *uuid.UUID
	CustomerID *uuid.UUID
}

type WalletTransactionListQuery struct {
	Before     *time.Time
	BeforeID   *uuid.UUID
	Limit      int
	CustomerID *uuid.UUID
	// SiteKind keeps one kind of place: HUB, COW_FIXED or COW_ROAMING. Rows
	// without a place, such as top-ups, are then left out.
	SiteKind string
}

// WalletTransactionView represents a wallet transaction for the CPO admin view.
type WalletTransactionView struct {
	ID               uuid.UUID        `json:"id"`
	CustomerID       uuid.UUID        `json:"customer_id"`
	CustomerName     string           `json:"customer_name"`
	CustomerEmail    string           `json:"customer_email"`
	Amount           decimal.Decimal  `json:"amount"`
	Currency         string           `json:"currency"`
	TransactionType  string           `json:"transaction_type"` // e.g., "DEBIT", "CREDIT"
	Status           string           `json:"status"`           // e.g., "SUCCESS", "FAILED", "PENDING"
	Description      *string          `json:"description,omitempty"`
	SessionID        *uuid.UUID       `json:"session_id,omitempty"`
	RoamingBookingID *uuid.UUID       `json:"roaming_booking_id,omitempty"`
	Site             *walletsite.Site `json:"site,omitempty"`
	RechargeOrderID  *uuid.UUID       `json:"recharge_order_id,omitempty"`
	// Office credit or correction (all absent on other rows): kind
	// OFFICE_CREDIT or OFFICE_CORRECTION, the reason, the internal staff
	// note, who did it and the dispute it answers.
	WalletAdjustmentID *uuid.UUID `json:"wallet_adjustment_id,omitempty"`
	Kind               string     `json:"kind,omitempty"`
	ReasonCategory     string     `json:"reason_category,omitempty"`
	ReasonLabel        string     `json:"reason_label,omitempty"`
	Note               string     `json:"note,omitempty"`
	CreatedByUserID    *uuid.UUID `json:"created_by_user_id,omitempty"`
	CreatedByName      string     `json:"created_by_name,omitempty"`
	SupportTicketID    *uuid.UUID `json:"support_ticket_id,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
}

// WalletTransactionListResponse is the paginated list of wallet transaction views.
type WalletTransactionListResponse struct {
	Transactions []WalletTransactionView `json:"transactions"`
	NextBefore   *time.Time              `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID              `json:"next_before_id,omitempty"`
	HasMore      bool                    `json:"has_more"`
}

type AnalyticsQuery struct {
	Period string `form:"period"` // "day", "week", "month", "year"
	Date   string `form:"date"`   // YYYY-MM-DD
}

type HubAnalyticsResponse struct {
	Hub       HubView           `json:"hub"`
	Analytics AnalyticsResponse `json:"analytics"`
	Chargers  []ChargerResponse `json:"chargers"`
}

type VehicleListQuery struct {
	Before     *time.Time
	BeforeID   *uuid.UUID
	Limit      int
	CustomerID *uuid.UUID
}

type VehicleView struct {
	ID            uuid.UUID  `json:"id"`
	CustomerID    uuid.UUID  `json:"customer_id"`
	CustomerName  string     `json:"customer_name"`
	CustomerEmail string     `json:"customer_email"`
	VehicleNumber string     `json:"vehicle_number"`
	Type          *string    `json:"type,omitempty"`
	Make          *string    `json:"make,omitempty"`
	Model         *string    `json:"model,omitempty"`
	LastCharged   *time.Time `json:"last_charged,omitempty"`
	DateAdded     time.Time  `json:"date_added"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type VehicleListResponse struct {
	Vehicles     []VehicleView `json:"vehicles"`
	NextBefore   *time.Time    `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID    `json:"next_before_id,omitempty"`
	HasMore      bool          `json:"has_more"`
}

type CustomerVisitCountView struct {
	CustomerID    uuid.UUID       `json:"customer_id"`
	FullName      string          `json:"full_name"`
	Email         string          `json:"email"`
	Phone         *string         `json:"phone,omitempty"`
	TotalSessions int64           `json:"total_sessions"`
	TotalUsageKWh decimal.Decimal `json:"total_usage_kwh"`
	LastSessionAt *time.Time      `json:"last_session_at,omitempty"`
}

type CustomerVisitCountListResponse struct {
	Customers    []CustomerVisitCountView `json:"customers"`
	HasMore      bool                     `json:"has_more"`
	NextBefore   *time.Time               `json:"next_before,omitempty"`
	NextBeforeID *uuid.UUID               `json:"next_before_id,omitempty"`
}

// CustomerRatingListQuery defines query parameters for listing customer ratings.
// Ratings are CPO-scoped, so cpo_id is always taken from the authenticated
// session and never accepted from the client.
type CustomerRatingListQuery struct {
	Before   *time.Time
	BeforeID *uuid.UUID
	Limit    int

	CustomerID *uuid.UUID
	ChargerID  *uuid.UUID
	HubID      *uuid.UUID
	SessionID  *uuid.UUID

	// Overall rating range filter (1..5). Inclusive.
	MinOverall  *int
	MaxOverall  *int
	HasReview   *bool
	MinStation  *int
	MaxStation  *int
	MinCharger  *int
	MaxCharger  *int
	SortBy      string
	SortOrder   string
	CursorValue *string
	CursorID    *uuid.UUID
}

// CustomerRatingView is the CPO admin projection of a single rating/review.
// It flattens the parent associations into display-friendly fields so the
// frontend does not need to walk nested objects.
type CustomerRatingView struct {
	ID            uuid.UUID  `json:"id"`
	CPOID         uuid.UUID  `json:"cpo_id"`
	CustomerID    uuid.UUID  `json:"customer_id"`
	CustomerName  string     `json:"customer_name"`
	CustomerEmail string     `json:"customer_email"`
	ChargerID     uuid.UUID  `json:"charger_id"`
	ChargerCode   string     `json:"charger_code"`
	ChargerName   string     `json:"charger_name"`
	HubID         *uuid.UUID `json:"hub_id,omitempty"`
	HubName       *string    `json:"hub_name,omitempty"`
	SessionID     *uuid.UUID `json:"session_id,omitempty"`

	OverallRating int     `json:"overall_rating"`
	StationRating *int    `json:"station_rating,omitempty"`
	ChargerRating *int    `json:"charger_rating,omitempty"`
	Reason        *string `json:"reason,omitempty"`

	CreatedAt time.Time                  `json:"created_at"`
	UpdatedAt time.Time                  `json:"updated_at"`
	Session   *CustomerRatingSessionView `json:"session,omitempty"`
}

type CustomerRatingSessionView struct {
	ID               uuid.UUID                    `json:"id"`
	Status           string                       `json:"status"`
	StartTime        time.Time                    `json:"start_time"`
	EndTime          *time.Time                   `json:"end_time,omitempty"`
	TotalKWh         string                       `json:"total_kwh"`
	TotalAmount      string                       `json:"total_amount"`
	Currency         string                       `json:"currency"`
	SettlementStatus string                       `json:"settlement_status"`
	Connector        *CustomerRatingConnectorView `json:"connector,omitempty"`
}
type CustomerRatingConnectorView struct {
	ID     uuid.UUID `json:"id"`
	Number int       `json:"number"`
	Type   string    `json:"type"`
}

type CustomerRatingListResponse struct {
	Ratings         []CustomerRatingView `json:"ratings"`
	NextBefore      *time.Time           `json:"next_before,omitempty"`
	NextBeforeID    *uuid.UUID           `json:"next_before_id,omitempty"`
	HasMore         bool                 `json:"has_more"`
	NextCursorValue *string              `json:"next_cursor_value,omitempty"`
	NextCursorID    *uuid.UUID           `json:"next_cursor_id,omitempty"`
}

// ChargerListQuery keeps charger-specific rating selection separate from the
// generic TenantListQuery used by unrelated CPO collections.
type ChargerListQuery struct {
	TenantListQuery
	UsageScope       string
	MinAverageRating *float64
	MaxAverageRating *float64
	HasRatings       *bool
	SortBy           string
	SortOrder        string
	CursorValue      *string
	CursorID         *uuid.UUID
}
