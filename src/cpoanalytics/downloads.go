package cpoanalytics

import (
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpopermissions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/models"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// CSV downloads. A file is made in full on disk before its first byte is
// sent, so a failure is an error answer and never half a file.

const (
	maxDownloadRows    = 200000
	maxDownloadsAtOnce = 2
	// downloadWait is how long a download waits for its turn.
	downloadWait = 20 * time.Second
	// downloadTime is the most time to make a file, and downloadSend to send
	// it; the server's own write limit is far shorter.
	downloadTime = 2 * time.Minute
	downloadSend = 10 * time.Minute

	// AuditReportDownloaded is the audit action of every download.
	AuditReportDownloaded = "REPORT_DOWNLOADED"

	// notShown stands for a name the staff member may not view.
	notShown = "Not shown"
)

// The files, by the name the download route takes.
const (
	ReportChargingSessions = "charging-sessions"
	ReportWalletLedger     = "wallet-ledger"
	ReportTopUps           = "top-ups"
	ReportVanBookings      = "van-bookings"
	ReportChargers         = "chargers"
	ReportGSTRegister      = "gst-register"
	ReportGSTSummary       = "gst-summary"
	ReportGSTDocuments     = "gst-documents"
)

var (
	errNoDownloads   = apiError(http.StatusForbidden, "cpo_permission_denied", "You do not have permission to download reports.")
	errNoReport      = apiError(http.StatusNotFound, "report_not_found", "There is no report with this name.")
	errDownloadsBusy = apiError(http.StatusServiceUnavailable, "downloads_busy", "Other reports are being made right now. Try again in a minute.")
)

// scope is what a report reads: one CPO, one range, and what the staff member
// may see.
type scope struct {
	viewer
	Period
	now time.Time
}

// report is one file. fill writes its rows in order.
type report struct {
	columns []string
	fill    func(database *gorm.DB, of scope, write func(cells ...any) error) error
}

var reports = map[string]report{
	ReportChargingSessions: chargingSessionsReport,
	ReportWalletLedger:     walletLedgerReport,
	ReportTopUps:           topUpsReport,
	ReportVanBookings:      vanBookingsReport,
	ReportChargers:         chargersReport,
	ReportGSTRegister:      gstRegisterReport,
	ReportGSTSummary:       gstSummaryReport,
	ReportGSTDocuments:     gstDocumentsReport,
}

// Download is a finished file. Close it to remove it.
type Download struct {
	Name string
	Rows int
	file *os.File
}

func (download *Download) Read(buffer []byte) (int, error) { return download.file.Read(buffer) }
func (download *Download) Seek(offset int64, whence int) (int64, error) {
	return download.file.Seek(offset, whence)
}

// Close closes and removes the file.
func (download *Download) Close() error {
	err := download.file.Close()
	_ = os.Remove(download.file.Name())
	return err
}

// ServeDownload makes one report and sends it as a file. An error is returned
// only while nothing was sent yet, for the route to answer.
func (service *Service) ServeDownload(writer http.ResponseWriter, request *http.Request, principal auth.Principal, name string, query Query) error {
	// The server's write limit is meant for small answers.
	_ = http.NewResponseController(writer).SetWriteDeadline(time.Now().Add(downloadWait + downloadTime + downloadSend))
	download, err := service.Download(request.Context(), principal, name, query)
	if err != nil {
		return err
	}
	defer download.Close()
	header := writer.Header()
	header.Set("Content-Type", "text/csv; charset=utf-8")
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": download.Name}))
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(writer, request, download.Name, time.Time{}, download)
	return nil
}

// Download makes one report for staff with reports.download, and logs who
// took which one. The caller closes it.
func (service *Service) Download(ctx context.Context, principal auth.Principal, name string, query Query) (*Download, error) {
	who, err := service.authorizeFor(ctx, principal, cpopermissions.ReportsDownload, errNoDownloads)
	if err != nil {
		return nil, err
	}
	made, known := reports[name]
	if !known {
		return nil, errNoReport
	}
	now := service.now()
	period, _, err := query.resolve(now)
	if err != nil {
		return nil, err
	}
	turn := time.NewTimer(downloadWait)
	defer turn.Stop()
	select {
	case service.downloads <- struct{}{}:
		defer func() { <-service.downloads }()
	case <-turn.C:
		return nil, errDownloadsBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTime)
	defer cancel()

	file, err := os.CreateTemp("", "cms-report-*.csv")
	if err != nil {
		return nil, fmt.Errorf("create report file: %w", err)
	}
	download := &Download{Name: fmt.Sprintf("%s_%s_to_%s.csv", name, period.From, period.To), file: file}
	// Gone from the folder at once where the system allows it, so a crash
	// leaves no customer data behind.
	_ = os.Remove(file.Name())
	if err := service.fill(ctx, made, scope{viewer: who, Period: period, now: now}, download); err != nil {
		_ = download.Close()
		return nil, err
	}
	audit := models.AuditLog{ID: uuid.New(), CPOID: &who.cpoID, UserID: &principal.UserID, Action: AuditReportDownloaded, Entity: "REPORT", CreatedAt: now,
		Details: models.JSONB{"report": name, "from": period.From, "to": period.To, "rows": download.Rows, "customer_names": who.names}}
	if err := service.database.WithContext(ctx).Create(&audit).Error; err != nil {
		_ = download.Close()
		return nil, fmt.Errorf("log report download: %w", err)
	}
	return download, nil
}

// fill reads the whole report from one moment of the database.
func (service *Service) fill(ctx context.Context, made report, of scope, download *Download) error {
	// The mark at the start lets Excel read Bengali and Hindi names.
	if _, err := io.WriteString(download.file, "\ufeff"); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	lines := csv.NewWriter(download.file)
	lines.UseCRLF = true
	if err := lines.Write(made.columns); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	line := make([]string, len(made.columns))
	write := func(cells ...any) error {
		if len(cells) != len(line) {
			return fmt.Errorf("report row has %d cells for %d columns", len(cells), len(line))
		}
		if download.Rows == service.maxRows {
			return apiError(http.StatusBadRequest, "report_too_large", "This report has more than "+indianNumber(service.maxRows)+" rows. Pick fewer days.")
		}
		download.Rows++
		for index, value := range cells {
			line[index] = cell(value)
		}
		return lines.Write(line)
	}
	err := service.database.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return made.fill(tx, of, write)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	lines.Flush()
	if err := lines.Error(); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	if _, err := download.file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind report: %w", err)
	}
	return nil
}

// each hands every row of a query to use, one at a time.
func each[T any](database *gorm.DB, use func(T) error, query string, arguments ...any) error {
	rows, err := database.Raw(query, arguments...).Rows()
	if err != nil {
		return fmt.Errorf("read report: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row T
		if err := database.ScanRows(rows, &row); err != nil {
			return fmt.Errorf("read report row: %w", err)
		}
		if err := use(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read report: %w", err)
	}
	return nil
}

// energy is kWh; a plain decimal is money.
type energy decimal.Decimal

// cell writes one value: money with 2 decimals, moments in Indian time, and
// text made safe.
func cell(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return safeText(value)
	case *string:
		if value != nil {
			return safeText(*value)
		}
	case decimal.Decimal:
		return money(value)
	case *decimal.Decimal:
		if value != nil {
			return money(*value)
		}
	case energy:
		return kwh(decimal.Decimal(value))
	case int64:
		return strconv.FormatInt(value, 10)
	case time.Time:
		return value.In(India).Format("2006-01-02 15:04:05")
	case *time.Time:
		if value != nil {
			return value.In(India).Format("2006-01-02 15:04:05")
		}
	case uuid.UUID:
		return value.String()
	case *uuid.UUID:
		if value != nil {
			return value.String()
		}
	default:
		return safeText(fmt.Sprint(value))
	}
	return ""
}

// safeText keeps a spreadsheet from running a customer's text as a formula:
// one that starts like a formula gets a leading apostrophe.
func safeText(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\x00", ""))
	if value != "" && strings.ContainsRune("=+-@\t\r\n", rune(value[0])) {
		return "'" + value
	}
	return value
}

// phoneText drops the + of an Indian number and keeps it text, so a
// spreadsheet neither runs it nor rounds it.
func phoneText(phone *string) string {
	if phone == nil {
		return ""
	}
	value := strings.TrimSpace(*phone)
	if strings.HasPrefix(value, "+91") && len(value) == 13 {
		return "91 " + value[3:]
	}
	return value
}

// Person is a customer as the lists join it.
type Person struct {
	FullName string
	Email    string
	Phone    *string
}

func (who viewer) contact(customer Person) (name, email, phone string) {
	if !who.names {
		return notShown, notShown, notShown
	}
	return customer.FullName, customer.Email, phoneText(customer.Phone)
}

// indianNumber groups digits the Indian way: 200000 is 2,00,000.
func indianNumber(value int) string {
	digits := strconv.Itoa(value)
	if len(digits) <= 3 {
		return digits
	}
	head, tail := digits[:len(digits)-3], digits[len(digits)-3:]
	for len(head) > 2 {
		tail = head[len(head)-2:] + "," + tail
		head = head[:len(head)-2]
	}
	return head + "," + tail
}
