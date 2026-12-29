package activity

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// entityKey stands for the row's own entity_id where a details key is asked.
const entityKey = "@entity"

// india is the zone dates in sentences are written in.
var india = time.FixedZone("IST", 5*3600+30*60)

// facts is one audit row with the names of everything it mentions.
type facts struct {
	at       time.Time
	entityID *uuid.UUID
	details  map[string]any
	names    map[uuid.UUID]string
	// customers: the reader may see customer names.
	customers bool
}

func (row facts) has(key string) bool { return row.text(key) != "" }

// text is a detail as words: "" when missing.
func (row facts) text(key string) string {
	if key == entityKey {
		if row.entityID == nil {
			return ""
		}
		return row.entityID.String()
	}
	switch value := row.details[key].(type) {
	case nil:
		return ""
	case string:
		return value
	case float64:
		return decimal.NewFromFloat(value).String()
	default:
		return fmt.Sprint(value)
	}
}

func (row facts) or(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// name is the present name of what key points at. Something deleted since
// has only the name its audit row kept (fallback), or its short code.
func (row facts) name(key, fallback string) string {
	value := row.text(key)
	id, err := uuid.Parse(value)
	if err != nil {
		return row.or(row.or(value, fallback), "(not recorded)")
	}
	return row.or(row.or(row.names[id], fallback), "(deleted since)")
}

func (row facts) customer(key string) string {
	if !row.customers {
		return "a customer"
	}
	if id, err := uuid.Parse(row.text(key)); err == nil && row.names[id] != "" {
		return row.names[id]
	}
	return "a customer"
}

func (row facts) fields(key string) map[string]any {
	values, _ := row.details[key].(map[string]any)
	return values
}

func (row facts) moment(key string) *time.Time { return moment(row.details[key]) }

func moment(value any) *time.Time {
	text, _ := value.(string)
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return nil
	}
	return &at
}

func inIndia(at time.Time) string { return at.In(india).Format("2 Jan 2006, 15:04") }

func (row facts) showOrHide(key string) string {
	if row.details[key] == true {
		return "showed customers"
	}
	return "hid from customers"
}

// ofTarget names what a price belongs to. Rows from before the target was
// recorded name only its kind.
func (row facts) ofTarget(kind, key string) string {
	if !row.has(key) {
		return "a " + kind
	}
	return kind + " " + row.name(key, "")
}

func (row facts) ofZone() string {
	if !row.has("zone_id") {
		return " for every Zone"
	}
	return " for Zone " + row.name("zone_id", "")
}

func (row facts) chargeOf() string {
	words := ""
	if row.has("customer_id") && row.customers {
		words += " of " + row.customer("customer_id")
	}
	if row.has("charger_id") {
		words += " at charger " + row.name("charger_id", "")
	}
	return words
}

func (row facts) billed() string {
	if !row.has("amount") {
		return ""
	}
	return ", billed " + rupees(row.details["amount"])
}

func (row facts) vanPriceOf() string {
	words := plain(row.text("channel")) + " van price of Zone " + row.name("zone_id", "")
	if row.has("user_group_id") {
		words += " for customer group " + row.name("user_group_id", "")
	}
	return words
}

func (row facts) unitPrice(values map[string]any) string {
	words := rupees(values["price_per_unit"])
	if values["visit_fee"] != nil && values["transport_fee"] != nil {
		words += " (visit fee " + rupees(values["visit_fee"]) + ", transport fee " + rupees(values["transport_fee"]) + ")"
	}
	return words
}

func (row facts) deletedPrice() string {
	if !row.has("price_per_unit") {
		return "a price"
	}
	return "the price " + rupees(row.details["price_per_unit"])
}

// fieldWords are the words for the fields a price or settings change can hold
// with their values; only these are ever shown with their values.
var fieldWords = map[string]string{
	"price_per_unit": "price", "idle_fee_per_min": "idle fee per minute", "currency": "currency", "is_active": "in use",
	"start_date": "start", "end_date": "end", "tariff_type": "price kind", "price_type": "charged by", "units": "unit",
	"wallet_min_balance": "lowest wallet balance to start", "wallet_buffer_min_balance": "wallet balance kept in reserve",
	"stuck_session_timeout_minutes": "stuck charge closes after",
	"charger_switching_enabled":     "charger reconnecting alert on", "charger_switching_count": "charger reconnecting alert at",
	"charger_switching_within_minutes": "charger reconnecting alert within",
	"charger_offline_enabled":          "charger offline alert on", "charger_offline_after_minutes": "charger offline alert after",
	"connector_fault_enabled": "connector fault alert on", "connector_fault_after_minutes": "connector fault alert after",
	"failed_starts_enabled": "failed starts alert on", "failed_starts_count": "failed starts alert at", "failed_starts_within_hours": "failed starts alert within",
	"dispute_waiting_enabled": "unanswered dispute alert on", "dispute_waiting_after_hours": "unanswered dispute alert after",
}

// Change is one value that changed. From is null when the old value was not
// recorded: price changes keep it from this release on.
type Change struct {
	Field string  `json:"field"`
	Label string  `json:"label"`
	From  *string `json:"from"`
	To    string  `json:"to"`
}

func (row facts) changes() []Change {
	result := []Change{}
	changed, previous := row.fields("changed_fields"), row.fields("previous_fields")
	for field, value := range changed {
		label, ok := fieldWords[field]
		if !ok {
			continue
		}
		change := Change{Field: field, Label: label, To: fieldValue(field, value)}
		if old, known := previous[field]; known {
			from := fieldValue(field, old)
			if from == change.To {
				continue
			}
			change.From = &from
		}
		result = append(result, change)
	}
	sort.Slice(result, func(i, j int) bool {
		// The price itself comes first.
		if first := result[i].Field == "price_per_unit"; first != (result[j].Field == "price_per_unit") {
			return first
		}
		return result[i].Field < result[j].Field
	})
	return result
}

func fieldValue(field string, value any) string {
	switch field {
	case "price_per_unit", "idle_fee_per_min", "wallet_min_balance", "wallet_buffer_min_balance":
		return rupees(value)
	case "stuck_session_timeout_minutes", "charger_switching_within_minutes", "charger_offline_after_minutes", "connector_fault_after_minutes":
		return minutes(fmt.Sprint(value))
	case "failed_starts_within_hours", "dispute_waiting_after_hours":
		if hours := fmt.Sprint(value); hours != "1" {
			return hours + " hours"
		}
		return "1 hour"
	case "charger_switching_count", "failed_starts_count":
		return fmt.Sprint(value) + " times"
	case "is_active", "charger_switching_enabled", "charger_offline_enabled", "connector_fault_enabled", "failed_starts_enabled", "dispute_waiting_enabled":
		if value == true {
			return "yes"
		}
		return "no"
	case "start_date", "end_date":
		if at := moment(value); at != nil {
			return inIndia(*at)
		}
		return "not set"
	}
	if value == nil {
		return "not set"
	}
	return plain(fmt.Sprint(value))
}

func changeList(changes []Change) string {
	parts := make([]string, 0, len(changes))
	for _, change := range changes {
		if change.From != nil {
			parts = append(parts, change.Label+" from "+*change.From+" to "+change.To)
		} else {
			parts = append(parts, change.Label+" to "+change.To)
		}
	}
	return strings.Join(parts, ", ")
}

func (row facts) priceChange(target string) string {
	changes := row.changes()
	if len(changes) == 0 {
		return "saved the price of " + target + " without a change"
	}
	if changes[0].Field == "price_per_unit" {
		words := "changed the price of " + target
		if changes[0].From != nil {
			words += " from " + *changes[0].From
		}
		words += " to " + changes[0].To
		if rest := changeList(changes[1:]); rest != "" {
			words += "; also " + rest
		}
		return words
	}
	return "changed the price rules of " + target + ": " + changeList(changes)
}

func (row facts) settingsChange() string {
	parts := []string{}
	if list := changeList(row.changes()); list != "" {
		parts = append(parts, list)
	}
	if row.details["invoice_logo_changed"] == true {
		parts = append(parts, "invoice logo")
	}
	if row.details["invoice_note_changed"] == true {
		parts = append(parts, "invoice note")
	}
	if len(parts) == 0 {
		return "saved the settings"
	}
	return "changed the settings: " + strings.Join(parts, ", ")
}

func (row facts) alertChange() string {
	list := changeList(row.changes())
	if list == "" {
		return "changed the office alerts"
	}
	return "changed the office alerts: " + list
}

// fieldList names the changed fields, never their values.
func (row facts) fieldList() string {
	names := []string{}
	switch fields := row.details["changed_fields"].(type) {
	case map[string]any:
		for field := range fields {
			names = append(names, plain(field))
		}
	case []any:
		for _, field := range fields {
			names = append(names, plain(fmt.Sprint(field)))
		}
	}
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)
	return " (" + strings.Join(names, ", ") + ")"
}

// plain turns a code into words: IN_PROGRESS is "in progress".
func plain(code string) string {
	if code == "" {
		return "(not recorded)"
	}
	words := strings.ToLower(strings.ReplaceAll(code, "_", " "))
	for code, right := range map[string]string{" id": " ID", "ocpp": "OCPP", "gst": "GST", "kw": "kW"} {
		words = strings.ReplaceAll(words, code, right)
	}
	return words
}

func title(code string) string {
	words := plain(code)
	return strings.ToUpper(words[:1]) + words[1:]
}

func minutes(value string) string {
	if value == "" {
		return "(not recorded)"
	}
	return value + " minutes"
}

// rupees writes an amount the Indian way with at least two decimals:
// 125000 is ₹1,25,000.00 and 0.1250 is ₹0.125.
func rupees(value any) string {
	if value == nil {
		return "(not recorded)"
	}
	amount, err := decimal.NewFromString(fmt.Sprint(value))
	if err != nil {
		return "(not recorded)"
	}
	sign := ""
	if amount.IsNegative() {
		sign, amount = "-", amount.Abs()
	}
	text := amount.StringFixed(4)
	for strings.HasSuffix(text, "0") && len(text)-strings.Index(text, ".") > 3 {
		text = text[:len(text)-1]
	}
	whole, rest, _ := strings.Cut(text, ".")
	if len(whole) > 3 {
		head, tail := whole[:len(whole)-3], whole[len(whole)-3:]
		for len(head) > 2 {
			head, tail = head[:len(head)-2], head[len(head)-2:]+","+tail
		}
		whole = head + "," + tail
	}
	return sign + "₹" + whole + "." + rest
}

func commandWords(kind string) string {
	switch kind {
	case "RESET":
		return "a restart"
	case "UNLOCK_CONNECTOR":
		return "an unlock"
	case "CLEAR_CACHE":
		return "a clear-memory command"
	case "CHANGE_AVAILABILITY":
		return "an on/off command"
	case "GET_CONFIGURATION":
		return "a request for its configuration"
	case "CHANGE_CONFIGURATION":
		return "a configuration change"
	case "TRIGGER_MESSAGE":
		return "a request for a status message"
	}
	return "a command (" + plain(kind) + ")"
}

func reportWords(name string) string {
	if name == "" {
		return "report"
	}
	return strings.ReplaceAll(strings.ReplaceAll(name, "-", " "), "gst", "GST")
}
