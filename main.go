package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/activity"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/broadcast"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowboard"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpoanalytics"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpomailbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerblock"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverdocs"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverduty"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/homecpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/integrations"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/invoice"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/liveops"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notifysettings"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/roaming"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/routes"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/subscriptions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/superadmin"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/support"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/webpush"
	"github.com/google/uuid"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	if err := homecpo.ValidateSettings(cfg); err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	gormDB, sqlDB, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	if err := db.ApplyMigrations(ctx, sqlDB); err != nil {
		return fmt.Errorf("apply database migrations: %w", err)
	}

	tokenManager, err := security.NewTokenManager(
		cfg.Auth.Issuer,
		cfg.Auth.Audience,
		cfg.Auth.AccessTTL,
		cfg.Auth.SigningKey,
		cfg.Auth.EncryptionKey,
	)
	if err != nil {
		return err
	}
	mailSecretBox, err := security.NewSecretBox(
		cfg.Auth.MailOutbox.KeyID,
		cfg.Auth.MailOutbox.Key,
	)
	if err != nil {
		return fmt.Errorf("initialize mail payload encryption: %w", err)
	}
	credentialSecretBox, err := security.NewSecretBox(
		cfg.Credentials.KeyID,
		cfg.Credentials.Key,
	)
	if err != nil {
		return fmt.Errorf("initialize credential encryption: %w", err)
	}
	outbox := cmsmail.NewOutbox(mailSecretBox)
	var superadminInvite db.SuperadminInvite
	if cfg.Mail.Enabled {
		superadminInvite = superadmin.BootstrapInvite(outbox)
	}
	if err := db.SeedSuperadmin(ctx, gormDB, cfg.Superadmin, superadminInvite); err != nil {
		return fmt.Errorf("seed initial superadmin: %w", err)
	}
	authService, err := auth.NewService(
		gormDB,
		cfg.Auth,
		cfg.Mail.Enabled,
		outbox,
		tokenManager,
	)
	if err != nil {
		return err
	}
	processInstanceKey := uuid.NewString()
	platformMaintenanceInstanceKey := processInstanceKey + ":platform-maintenance"
	halReconcilerInstanceKey := processInstanceKey + ":hal-reconciler"
	chargerOperationRecoveryInstanceKey := processInstanceKey + ":charger-operation-recovery"
	operationalRetentionInstanceKey := processInstanceKey + ":operational-retention"
	mailOutboxInstanceKey := processInstanceKey + ":mail-outbox"
	invoiceWorkerInstanceKey := processInstanceKey + ":invoice-worker"
	subscriptionLifecycleInstanceKey := processInstanceKey + ":subscription-lifecycle"
	dutyLimitInstanceKey := processInstanceKey + ":" + driverduty.WorkerName
	roamingWorkerInstanceKey := processInstanceKey + ":" + roaming.WorkerName
	rechargeCheckInstanceKey := processInstanceKey + ":" + customerauth.RechargeCheckWorkerName
	officeInstanceKey := processInstanceKey + ":" + office.WorkerName
	newsInstanceKey := processInstanceKey + ":" + broadcast.WorkerName
	platformService := platformops.NewService(gormDB, cfg.Platform)
	invoiceService, err := invoice.NewService(gormDB, cfg.Invoice, cfg.Mail.DisplayLocation)
	if err != nil {
		return fmt.Errorf("initialize invoice service: %w", err)
	}
	superadminService := superadmin.NewService(gormDB, platformService, outbox, cfg.Mail.Enabled)
	subscriptionService := subscriptions.NewService(gormDB, platformService).WithOutbox(outbox)
	supportService := support.NewService(gormDB).WithNotificationDelivery(outbox, platformService, cfg.Frontend)
	halOperations := halops.New(gormDB, cfg.HAL)
	platformService.WithHALFactRequeuer(halOperations)
	liveOperations := liveops.New(gormDB, cfg.HAL)
	operationalEvents := operationalrealtime.New(gormDB, cfg.Platform)
	inboxWriter := inbox.NewWriter(operationalEvents)
	supportService.WithInbox(inboxWriter)
	webPushService, err := webpush.NewService(ctx, gormDB, credentialSecretBox, cfg.Mail.FromAddress)
	if err != nil {
		return err
	}
	// Without mail the office still has its bell list and pop-ups.
	officeOutbox := outbox
	if !cfg.Mail.Enabled {
		officeOutbox = nil
	}
	officeService := office.NewService(gormDB, operationalEvents, officeOutbox, webPushService)
	mailboxService := cpomailbox.NewService(gormDB, credentialSecretBox, cfg.Mail, officeService)
	supportService.WithOffice(officeService)
	subscriptionService.WithOffice(officeService)
	platformService.WithExpectedWorkers([]platformops.WorkerSpec{
		{Name: "platform-maintenance", InstanceKey: platformMaintenanceInstanceKey, Required: true, Enabled: true},
		{Name: "hal-reconciler", InstanceKey: halReconcilerInstanceKey, Required: true, Enabled: halOperations.Available()},
		{Name: "charger-operation-recovery", InstanceKey: chargerOperationRecoveryInstanceKey, Required: true, Enabled: halOperations.Available()},
		{Name: "operational-retention", InstanceKey: operationalRetentionInstanceKey, Required: false, Enabled: true},
		{Name: "mail-outbox", InstanceKey: mailOutboxInstanceKey, Required: true, Enabled: cfg.Mail.Enabled},
		{Name: "invoice-worker", InstanceKey: invoiceWorkerInstanceKey, Required: true, Enabled: true},
		{Name: "subscription-lifecycle", InstanceKey: subscriptionLifecycleInstanceKey, Required: true, Enabled: true},
		{Name: driverduty.WorkerName, InstanceKey: dutyLimitInstanceKey, Required: true, Enabled: true},
		{Name: roaming.WorkerName, InstanceKey: roamingWorkerInstanceKey, Required: true, Enabled: true},
		// Not required: charging goes on without notifications.
		{Name: office.WorkerName, InstanceKey: officeInstanceKey, Required: false, Enabled: true},
		{Name: broadcast.WorkerName, InstanceKey: newsInstanceKey, Required: false, Enabled: true},
		// Not required: Razorpay being slow must never take the server out.
		{Name: customerauth.RechargeCheckWorkerName, InstanceKey: rechargeCheckInstanceKey, Required: false, Enabled: true},
	})
	halOperations.WithWorkerObserver(platformService, "hal-reconciler", halReconcilerInstanceKey)
	operationalEvents.WithWorkerObserver(platformService, "operational-retention", operationalRetentionInstanceKey)
	cpoService := cpo.NewService(gormDB, outbox, cfg.Mail.Enabled, cfg.ChargerConnectionURL).
		WithFrontendLinks(cfg.Frontend).
		WithPlatformEvents(platformService).
		WithOperationalCapabilities(halOperations, liveOperations).
		WithOperationalEvents(operationalEvents).
		WithInvoices(invoiceService)
	if _, err := homecpo.Seed(ctx, gormDB, cfg.HomeCPO, cfg.Superadmin.Email, homecpo.Dependencies{
		Outbox: outbox, MailEnabled: cfg.Mail.Enabled, Events: platformService, Frontend: cfg.Frontend,
	}); err != nil {
		return fmt.Errorf("seed home CPO: %w", err)
	}
	customerAuthService, err := customerauth.NewService(
		gormDB, cfg.Auth, cfg.Mail.Enabled, outbox, tokenManager,
	)
	if err != nil {
		return err
	}
	// The CoW Driver plane shares keys with the CMS token manager but uses a
	// distinct audience, so its tokens never parse as staff/customer tokens.
	driverTokenManager, err := security.NewTokenManager(
		cfg.Auth.Issuer,
		cfg.Auth.Audience+driverauth.AudienceSuffix,
		cfg.Auth.AccessTTL,
		cfg.Auth.SigningKey,
		cfg.Auth.EncryptionKey,
	)
	if err != nil {
		return err
	}
	driverAuthService, err := driverauth.NewService(gormDB, cfg.Auth, cfg.Mail.Enabled, outbox, driverTokenManager)
	if err != nil {
		return err
	}
	notifier := notify.New(operationalEvents).WithInbox(inboxWriter).WithOffice(officeService)
	go officeService.Run(ctx, platformService, officeInstanceKey)
	broadcastService := broadcast.NewService(gormDB, notifier, officeService)
	go broadcastService.Run(ctx, platformService, newsInstanceKey)
	customerAuthService.WithHALOperations(halOperations, liveOperations, cfg.HAL).WithOperationalEvents(operationalEvents).WithInvoices(invoiceService).WithNotifier(notifier)
	integrationService := integrations.NewService(gormDB, credentialSecretBox)
	customerAuthService.WithRazorpayCredentialResolver(func(
		ctx context.Context,
		cpoID uuid.UUID,
	) (customerauth.RazorpayCredentials, error) {
		credentials, err := integrationService.ResolveRazorpay(ctx, cpoID)
		if err != nil {
			return customerauth.RazorpayCredentials{}, err
		}
		return customerauth.RazorpayCredentials{
			KeyID: credentials.KeyID, KeySecret: credentials.KeySecret,
			WebhookSecret: credentials.WebhookSecret,
		}, nil
	})
	go customerAuthService.RunRechargeCheck(ctx, customerauth.RechargeCheckEvery, platformService, rechargeCheckInstanceKey)
	// Maps plug for ROAMING road distances: the provider is the backend-only
	// maps_provider_setting row, re-read every 30 s. An unusable provider is
	// logged and only stops quotes; it never stops the server.
	mapsService := maps.NewService(gormDB, maps.DefaultRegistry(), cfg.Maps, platformService)
	if err := mapsService.Refresh(ctx); err != nil {
		return fmt.Errorf("load maps provider setting: %w", err)
	}
	go mapsService.RunRefresh(ctx, maps.RefreshEvery)
	go platformService.RunMaintenance(ctx, platformMaintenanceInstanceKey)
	if halOperations.Available() {
		go halOperations.RunReconciler(ctx, time.Minute)
		recoveryCtx, stopRecovery := context.WithCancel(ctx)
		recoveryDone := make(chan struct{})
		go func() {
			defer close(recoveryDone)
			cpoService.RunChargerOperationRecovery(recoveryCtx, platformService, chargerOperationRecoveryInstanceKey)
		}()
		defer func() { stopRecovery(); <-recoveryDone }()
	}
	go operationalEvents.RunRetention(ctx, cfg.Platform.MaintenanceEvery)
	go subscriptionService.RunLifecycle(ctx, cfg.Platform.MaintenanceEvery, platformService, subscriptionLifecycleInstanceKey)
	invoiceService.WithWorkerObserver(platformService, "invoice-worker", invoiceWorkerInstanceKey)

	if cfg.Mail.Enabled {
		sender, err := cmsmail.NewSMTPSender(cfg.Mail)
		if err != nil {
			return err
		}
		worker := cmsmail.NewWorker(
			gormDB,
			mailSecretBox,
			sender,
			cfg.Mail.WorkerPoll,
			cfg.Mail.SendTimeout,
		).WithObserver(
			platformService,
			"mail-outbox",
			mailOutboxInstanceKey,
		).WithBrands(invoice.NewMailBrands(gormDB).Load).WithMailboxes(mailboxService)
		go worker.Run(ctx)
		invoiceService.WithDeliverySender(cmsmail.InvoiceSender{Ours: sender, Mailboxes: mailboxService})
	}
	go invoiceService.Run(ctx)

	cpoService.WithChargingSessionCloser(func(
		ctx context.Context,
		cpoID, staffUserID, sessionID uuid.UUID,
		reason string,
	) (cpo.ChargingSessionCloseResult, error) {
		result, err := customerAuthService.CloseChargingSessionByCPO(ctx, cpoID, staffUserID, sessionID, reason)
		if err != nil {
			var reasonErr *customerauth.CPOSessionCloseReasonError
			switch {
			case errors.As(err, &reasonErr):
				return cpo.ChargingSessionCloseResult{}, &auth.APIError{
					Status:  http.StatusBadRequest,
					Code:    "invalid_close_reason",
					Message: reasonErr.Error(),
				}
			case errors.Is(err, customerauth.ErrCPOSessionCloseNotFound):
				return cpo.ChargingSessionCloseResult{}, &auth.APIError{
					Status:  http.StatusNotFound,
					Code:    "charging_session_not_found",
					Message: "Charging session not found.",
				}
			case errors.Is(err, customerauth.ErrCPOSessionCloseNotAllowed):
				return cpo.ChargingSessionCloseResult{}, &auth.APIError{
					Status:  http.StatusConflict,
					Code:    "session_not_closable",
					Message: "Charging session cannot be closed in its current state.",
				}
			case errors.Is(err, customerauth.ErrCPOSessionCloseHALUnavailable):
				return cpo.ChargingSessionCloseResult{}, &auth.APIError{
					Status:  http.StatusServiceUnavailable,
					Code:    "hal_unavailable",
					Message: "The charger gateway did not answer. Your close is saved and will finish by itself once it does. If the car is still charging then, the charge continues and you can close it again.",
				}
			default:
				return cpo.ChargingSessionCloseResult{}, err
			}
		}
		return cpo.ChargingSessionCloseResult{
			SessionID:        result.SessionID,
			Status:           result.Status,
			SettlementStatus: result.SettlementStatus,
			ClosedBy:         result.ClosedBy,
			ClosedAt:         result.ClosedAt,
			CloseReason:      result.CloseReason,
			MeterStopWh:      result.MeterStopWh,
			TotalKWh:         result.TotalKWh,
			TotalAmount:      result.TotalAmount,
			Currency:         result.Currency,
		}, nil
	})

	httpRouter := routes.New(
		sqlDB,
		authService,
		customerAuthService,
		cpoService,
		integrationService,
		platformService,
		subscriptionService,
		supportService,
		cfg.CORSAllowAll,
		cfg.APIDocsEnabled,
		os.Stdout,
		cfg.LogLevel == config.LogLevelDebug,
		superadminService,
	)
	walletAdjustService := walletadjust.NewService(gormDB).WithNotifier(notifier)
	customerBlockService := customerblock.NewService(gormDB).WithNotifier(notifier)
	routes.RegisterCPOCustomerAccountRoutes(httpRouter, authService, walletAdjustService, customerBlockService)
	routes.RegisterCPOAnalyticsRoutes(httpRouter, authService, cpoanalytics.NewService(gormDB))
	notifySettingsService := notifysettings.NewService(gormDB, operationalEvents)
	routes.RegisterNotificationRoutes(httpRouter, customerAuthService, driverAuthService, inbox.NewService(gormDB), notifySettingsService)
	routes.RegisterCPONotificationCenterRoutes(httpRouter, authService, notifySettingsService, officeService, broadcastService, mailboxService, webPushService)
	dutyService := driverduty.NewService(gormDB).WithNotifier(notifier)
	if len(cfg.DriverDocuments.Key) > 0 {
		documentStore, err := driverdocs.NewDocumentStore(cfg.DriverDocuments.StorageRoot, cfg.DriverDocuments.KeyID, cfg.DriverDocuments.Key)
		if err != nil {
			log.Fatalf("driver document store: %v", err)
		}
		dutyService.SetDocumentStore(documentStore)
	} else {
		log.Printf("DRIVER_DOCUMENT_ENCRYPTION_KEY_B64 is not set; CoW Driver document uploads are disabled")
	}
	go dutyService.RunDutyLimits(ctx, 30*time.Second, platformService, dutyLimitInstanceKey)
	fleetService := cowfleet.NewService(gormDB).WithNotifier(notifier)
	fleetService.SetLiveStatus(liveOperations)
	boardService := cowboard.NewService(gormDB, fleetService)
	activityService := activity.NewService(gormDB)
	routes.RegisterCPOBoardRoutes(httpRouter, authService, boardService)
	routes.RegisterCPOActivityRoutes(httpRouter, authService, activityService)
	pricingService := cowpricing.NewService(gormDB)
	routes.RegisterDriverRoutes(httpRouter, driverAuthService, dutyService)
	routes.RegisterDriverStreamRoutes(httpRouter, driverAuthService, operationalEvents, func(ctx context.Context, cpoID, driverID uuid.UUID) (map[notify.Topic]bool, error) {
		return notify.Muted(ctx, gormDB, notify.AudienceDriver, cpoID, driverID)
	})
	routes.RegisterCPODutyRoutes(httpRouter, authService, dutyService)
	routes.RegisterCPOFleetRoutes(httpRouter, authService, fleetService)
	routes.RegisterCPOPricingRoutes(httpRouter, authService, pricingService)
	routes.RegisterDriverFleetRoutes(httpRouter, driverAuthService, fleetService)
	roamingService := roaming.NewService(gormDB, mapsService, customerAuthService, cfg.Roaming).
		WithNotifier(notifier).
		WithCodeBox(credentialSecretBox).
		WithInvoices(invoiceService)
	routes.RegisterRoamingRoutes(httpRouter, customerAuthService, driverAuthService, roamingService)
	routes.RegisterCPORoamingRoutes(httpRouter, authService, roamingService)
	go roamingService.RunWorker(ctx, roaming.WorkerEvery, platformService, roamingWorkerInstanceKey)
	server := &http.Server{
		Addr:              cfg.HTTPAddress,
		Handler:           httpRouter,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("EV CMS listening on http://%s", cfg.HTTPAddress)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
	case <-ctx.Done():
	}

	shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownContext); err != nil {
		return fmt.Errorf("shut down HTTP server: %w", err)
	}

	return nil
}
