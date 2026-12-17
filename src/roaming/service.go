package roaming

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"gorm.io/gorm"
)

// Service is CoW ROAMING van booking.
type Service struct {
	database    *gorm.DB
	maps        MapsPlug
	customers   *customerauth.Service
	notifier    *notify.Publisher
	codes       *security.SecretBox
	now         func() time.Time
	searchReuse time.Duration

	mu       sync.Mutex
	searches map[searchOwner]*searchResult
	invoices InvoiceOpener
}

// NewService builds van booking. customers supplies the customer rules
// (CoW access, car and address, wallet money) shared with charging.
func NewService(database *gorm.DB, plug MapsPlug, customers *customerauth.Service, cfg config.Roaming) *Service {
	return &Service{
		database: database, maps: plug, customers: customers, searchReuse: cfg.SearchReuse,
		now:      func() time.Time { return time.Now().UTC() },
		searches: map[searchOwner]*searchResult{},
	}
}

// WithNotifier sets the message publisher (nil publishes nothing).
func (service *Service) WithNotifier(notifier *notify.Publisher) *Service {
	service.notifier = notifier
	return service
}

// WithCodeBox sets the key that seals the customer's 6-digit code.
func (service *Service) WithCodeBox(box *security.SecretBox) *Service {
	service.codes = box
	return service
}

func requireContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func apiError(status int, code, message string) *customerauth.APIError {
	return &customerauth.APIError{Status: status, Code: code, Message: message}
}

// Errors shared by the van booking routes.
var (
	errVehicleDetails = apiError(http.StatusUnprocessableEntity, "vehicle_details_required",
		"Van booking needs the car's battery capacity and connector types.")
	errAddressPin = apiError(http.StatusUnprocessableEntity, "address_pin_required",
		"Van booking needs a pin on the map for the address. Drop a pin and try again.")
	errMapsUnavailable = apiError(http.StatusServiceUnavailable, "maps_unavailable",
		"Van distances are not available right now. Try again in a minute.")
	errLookupLimit = apiError(http.StatusTooManyRequests, "lookup_limit_reached",
		"Too many new van searches. Wait a few minutes or refresh the list you have.")
	errSearchExpired = apiError(http.StatusConflict, "search_expired",
		"This van list is too old. Search again.")
	errBookingNotFound = apiError(http.StatusNotFound, "booking_not_found", "The booking was not found.")
	errBookingNotOpen  = apiError(http.StatusConflict, "booking_not_open", "The booking is already closed.")
)

// mapsError turns a maps failure into the customer answer (rule 5: no quote).
func mapsError(err error) error {
	switch {
	case errors.Is(err, maps.ErrLookupLimit):
		return errLookupLimit
	case errors.Is(err, maps.ErrInvalidRequest):
		return err
	default:
		return errMapsUnavailable
	}
}
