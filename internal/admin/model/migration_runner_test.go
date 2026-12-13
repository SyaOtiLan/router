package model

import (
	"strings"
	"testing"

	"github.com/yeying-community/router/common/config"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestEnsureVersionedMigrationsCurrentRejectsMissingVersion(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	migrations := []versionedMigration{
		{Version: "one", Description: "one", Up: func(*gorm.DB) error { return nil }},
		{Version: "two", Description: "two", Up: func(*gorm.DB) error { return nil }},
	}
	if err := db.Create(&SchemaMigration{Scope: migrationScopeMain, Version: "one", Description: "one"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := ensureVersionedMigrationsCurrent(db, migrationScopeMain, migrations); err == nil || !strings.Contains(err.Error(), "two") {
		t.Fatalf("ensure current error = %v, want missing version", err)
	}
}

func TestEnsureVersionedMigrationsCurrentAcceptsAllVersions(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	migrations := []versionedMigration{
		{Version: "one", Description: "one", Up: func(*gorm.DB) error { return nil }},
		{Version: "two", Description: "two", Up: func(*gorm.DB) error { return nil }},
	}
	for _, version := range []string{"one", "two"} {
		if err := db.Create(&SchemaMigration{Scope: migrationScopeMain, Version: version, Description: version}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := ensureVersionedMigrationsCurrent(db, migrationScopeMain, migrations); err != nil {
		t.Fatalf("ensure current: %v", err)
	}
}

func TestRunVersionedMigrationsIsIdempotent(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	called := 0
	migrations := []versionedMigration{{
		Version:     "one",
		Description: "one",
		Up: func(tx *gorm.DB) error {
			called++
			return tx.Exec("CREATE TABLE migration_fixture (id integer)").Error
		},
	}}
	if err := runVersionedMigrations(db, migrationScopeMain, migrations); err != nil {
		t.Fatal(err)
	}
	if err := runVersionedMigrations(db, migrationScopeMain, migrations); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("migration callback called %d times, want 1", called)
	}
	var count int64
	if err := db.Model(&SchemaMigration{}).Where("scope = ? AND version = ?", migrationScopeMain, "one").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("migration record count = %d, want 1", count)
	}
}

func TestMainVersionedMigrationsExposeCurrentCatalog(t *testing.T) {
	if len(mainVersionedMigrations()) == 0 || len(logVersionedMigrations()) == 0 {
		t.Fatal("migration catalogs must not be empty")
	}
	for _, migrations := range [][]versionedMigration{mainVersionedMigrations(), logVersionedMigrations()} {
		seen := map[string]struct{}{}
		for _, migration := range migrations {
			if migration.Version == "" || migration.Up == nil {
				t.Fatalf("invalid migration: %+v", migration)
			}
			if _, exists := seen[migration.Version]; exists {
				t.Fatalf("duplicate migration version %s", migration.Version)
			}
			seen[migration.Version] = struct{}{}
		}
	}
}

func TestCorrectDeepSeekFlashChannelTypeRestoresTextEndpointCandidates(t *testing.T) {
	db := newProviderMigrationTestDB(t)
	if err := db.AutoMigrate(&PlatformChannel{}, &ChannelModel{}, &ChannelModelPriceComponent{}, &ChannelModelEndpoint{}, &ChannelModelEndpointTestResult{}); err != nil {
		t.Fatal(err)
	}
	if err := upsertProviderMigrationProvidersWithDB(db, "deepseek"); err != nil {
		t.Fatal(err)
	}
	channels := []PlatformChannel{
		{Id: "deepseek-01", Name: "deepseek-01", Protocol: "deepseek"},
		{Id: "other-01", Name: "other-01", Protocol: "openai"},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	for _, channel := range channels {
		if err := db.Create(&ChannelModel{
			ChannelId: channel.Id, Model: "deepseek-flash", UpstreamModel: "deepseek-flash", Provider: "deepseek",
			Type: ProviderModelTypeImage, Endpoint: ChannelModelEndpointImages, Selected: true,
			PriceUnit: ProviderPriceUnitPer1KTokens,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	explicit := []ChannelModelEndpoint{
		{ChannelId: "deepseek-01", Model: "deepseek-flash", Endpoint: ChannelModelEndpointResponses, Enabled: true},
		{ChannelId: "deepseek-01", Model: "deepseek-flash", Endpoint: ChannelModelEndpointChat, DisabledBy: "runtime", DisabledReason: "upstream unavailable", DisabledAt: 123},
	}
	if err := db.Create(&explicit).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := correctDeepSeekFlashChannelTypeWithDB(db); err != nil {
			t.Fatal(err)
		}
	}

	var row ChannelModel
	if err := db.Take(&row, "channel_id = ? AND model = ?", "deepseek-01", "deepseek-flash").Error; err != nil {
		t.Fatal(err)
	}
	if row.Type != ProviderModelTypeText || row.Endpoint != ChannelModelEndpointResponses ||
		!row.Selected || row.PublishEnabled || row.PriceUnit != ProviderPriceUnitPer1KTokens {
		t.Fatalf("unexpected migrated channel model: %#v", row)
	}
	var other ChannelModel
	if err := db.Take(&other, "channel_id = ? AND model = ?", "other-01", "deepseek-flash").Error; err != nil {
		t.Fatal(err)
	}
	if other.Type != ProviderModelTypeImage || other.Endpoint != ChannelModelEndpointImages {
		t.Fatalf("migration changed another protocol: %#v", other)
	}
	candidates, err := ListChannelModelEndpointCandidatesByChannelIDWithDB(db, "deepseek-01", "deepseek-flash", "")
	if err != nil {
		t.Fatal(err)
	}
	byEndpoint := make(map[string]ChannelModelEndpoint, len(candidates))
	for _, candidate := range candidates {
		byEndpoint[candidate.Endpoint] = candidate
	}
	if len(byEndpoint) != 3 || !byEndpoint[ChannelModelEndpointResponses].Enabled {
		t.Fatalf("unexpected endpoint candidates: %#v", candidates)
	}
	for _, path := range []string{ChannelModelEndpointChat, ChannelModelEndpointMessages} {
		candidate, exists := byEndpoint[path]
		if !exists || candidate.Enabled {
			t.Fatalf("want disabled candidate %s, got %#v", path, candidates)
		}
		if err := ValidateManualChannelEndpointEnableWithDB(db, "deepseek-01", row, path); err != nil {
			t.Fatalf("cannot enable %s: %v", path, err)
		}
	}
	chat := byEndpoint[ChannelModelEndpointChat]
	if chat.DisabledBy != "runtime" || chat.DisabledAt != 123 || chat.DisabledReason != "upstream unavailable" {
		t.Fatalf("migration changed the recorded disabled state: %#v", chat)
	}
}

func TestEnsureProcurementCostTablesWithDBRepairsMissingCostPerUnitColumn(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE channel_procurement_batches (
			id char(36) PRIMARY KEY,
			channel_id char(36) NOT NULL,
			resource_type varchar(32) NOT NULL DEFAULT '',
			quota_type varchar(32) NOT NULL DEFAULT '',
			scope_type varchar(32) NOT NULL DEFAULT 'global',
			scope_value varchar(191) NOT NULL DEFAULT '',
			capacity_unit varchar(32) NOT NULL DEFAULT '',
			capacity_total double precision NOT NULL DEFAULT 0,
			capacity_effective double precision NOT NULL DEFAULT 0,
			capacity_remaining double precision NOT NULL DEFAULT 0,
			purchase_currency varchar(16) NOT NULL DEFAULT '',
			purchase_amount double precision NOT NULL DEFAULT 0,
			purchase_fx_rate double precision NOT NULL DEFAULT 0,
			purchase_cost_amount double precision NOT NULL DEFAULT 0,
			cost_source varchar(32) NOT NULL DEFAULT '',
			cost_status varchar(32) NOT NULL DEFAULT 'cost_unconfigured',
			valid_from bigint NOT NULL DEFAULT 0,
			expire_at bigint NOT NULL DEFAULT 0,
			reset_cycle varchar(32) NOT NULL DEFAULT 'none',
			source_snapshot_id char(36) NOT NULL DEFAULT '',
			source_snapshot_item_id char(36) NOT NULL DEFAULT '',
			source_ref varchar(191) NOT NULL DEFAULT '',
			metadata text,
			created_at bigint,
			updated_at bigint
		)
	`).Error; err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	if db.Migrator().HasColumn(&ChannelProcurementBatch{}, "CostPerUnitAmount") {
		t.Fatalf("legacy table unexpectedly has cost_per_unit_amount")
	}

	if err := ensureProcurementCostTablesWithDB(db); err != nil {
		t.Fatalf("ensure procurement tables: %v", err)
	}

	if !db.Migrator().HasColumn(&ChannelProcurementBatch{}, "CostPerUnitAmount") {
		t.Fatalf("cost_per_unit_amount column was not repaired")
	}
	if !db.Migrator().HasColumn(&ChannelProcurementBatch{}, "WindowStartedAt") {
		t.Fatalf("window_started_at column was not added")
	}
	if !db.Migrator().HasColumn(&ChannelProcurementBatch{}, "WindowRemaining") {
		t.Fatalf("window_remaining column was not added")
	}
	if !db.Migrator().HasTable(&RequestProcurementConsumption{}) {
		t.Fatalf("request procurement consumption table was not created")
	}
}

func TestDropChannelModelInactiveWithDB(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE channel_models (
			channel_id varchar(64) NOT NULL,
			model varchar(255) NOT NULL,
			upstream_model varchar(255) NOT NULL DEFAULT '',
			selected boolean DEFAULT false,
			inactive boolean DEFAULT false,
			disabled_reason text,
			disabled_at bigint,
			disabled_by varchar(64) NOT NULL DEFAULT '',
			PRIMARY KEY (channel_id, model)
		)
	`).Error; err != nil {
		t.Fatalf("create legacy channel_models: %v", err)
	}
	if !db.Migrator().HasColumn(ChannelModelsTableName, "inactive") {
		t.Fatalf("legacy table missing inactive column before migration")
	}

	if err := dropChannelModelInactiveWithDB(db); err != nil {
		t.Fatalf("drop channel model inactive: %v", err)
	}

	if db.Migrator().HasColumn(ChannelModelsTableName, "inactive") {
		t.Fatalf("inactive column still exists after migration")
	}
}

func TestRestoreCompletedChannelModelTestOperationsWithDB(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&AsyncTask{}); err != nil {
		t.Fatalf("migrate async tasks: %v", err)
	}
	rows := []AsyncTask{
		{
			Id:           "completed-unsupported",
			Type:         AsyncTaskTypeChannelModelTest,
			Status:       AsyncTaskStatusFailed,
			Result:       `{"status":"unsupported","supported":false,"message":"not supported"}`,
			ErrorMessage: "not supported",
		},
		{
			Id:           "completed-skipped",
			Type:         AsyncTaskTypeChannelModelTest,
			Status:       AsyncTaskStatusFailed,
			Result:       `{"status":"skipped","supported":false,"message":"not applicable"}`,
			ErrorMessage: "not applicable",
		},
		{
			Id:           "actual-execution-failure",
			Type:         AsyncTaskTypeChannelModelTest,
			Status:       AsyncTaskStatusFailed,
			Result:       "",
			ErrorMessage: "connection reset",
		},
		{
			Id:           "invalid-result",
			Type:         AsyncTaskTypeChannelModelTest,
			Status:       AsyncTaskStatusFailed,
			Result:       "not-json",
			ErrorMessage: "decode failed",
		},
		{
			Id:           "invalid-conclusion",
			Type:         AsyncTaskTypeChannelModelTest,
			Status:       AsyncTaskStatusFailed,
			Result:       `{"status":"unknown"}`,
			ErrorMessage: "unknown conclusion",
		},
		{
			Id:           "other-operation",
			Type:         AsyncTaskTypeChannelRefreshModels,
			Status:       AsyncTaskStatusFailed,
			Result:       `{"status":"unsupported"}`,
			ErrorMessage: "refresh failed",
		},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed async tasks: %v", err)
	}

	if err := restoreCompletedChannelModelTestOperationsWithDB(db); err != nil {
		t.Fatalf("restore completed model tests: %v", err)
	}

	assertStatus := func(id string, wantStatus string, wantError string) {
		t.Helper()
		row := AsyncTask{}
		if err := db.First(&row, "id = ?", id).Error; err != nil {
			t.Fatalf("load %s: %v", id, err)
		}
		if row.Status != wantStatus || row.ErrorMessage != wantError {
			t.Fatalf("%s status/error = %q/%q, want %q/%q", id, row.Status, row.ErrorMessage, wantStatus, wantError)
		}
	}
	assertStatus("completed-unsupported", AsyncTaskStatusSucceeded, "")
	assertStatus("completed-skipped", AsyncTaskStatusSucceeded, "")
	assertStatus("actual-execution-failure", AsyncTaskStatusFailed, "connection reset")
	assertStatus("invalid-result", AsyncTaskStatusFailed, "decode failed")
	assertStatus("invalid-conclusion", AsyncTaskStatusFailed, "unknown conclusion")
	assertStatus("other-operation", AsyncTaskStatusFailed, "refresh failed")
}

func TestBackfillLogRouteModelNamesWithDB(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&Log{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	rows := []Log{
		{Id: "legacy-empty", ModelName: "qwen3.7-plus"},
		{Id: "keep-request", ModelName: "qwen3.7-plus-2026-05-26", RequestModelName: "qwen3.7-plus"},
		{Id: "keep-actual", ModelName: "gpt-5", ActualModelName: "gpt-5-upstream"},
		{Id: "blank-model"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("create logs: %v", err)
	}

	if err := backfillLogRouteModelNamesWithDB(db); err != nil {
		t.Fatalf("backfill route model names: %v", err)
	}

	var legacy Log
	if err := db.First(&legacy, "id = ?", "legacy-empty").Error; err != nil {
		t.Fatalf("load legacy-empty: %v", err)
	}
	if legacy.RequestModelName != "qwen3.7-plus" || legacy.ActualModelName != "qwen3.7-plus" {
		t.Fatalf("legacy names request=%q actual=%q", legacy.RequestModelName, legacy.ActualModelName)
	}
	var keepRequest Log
	if err := db.First(&keepRequest, "id = ?", "keep-request").Error; err != nil {
		t.Fatalf("load keep-request: %v", err)
	}
	if keepRequest.RequestModelName != "qwen3.7-plus" || keepRequest.ActualModelName != "qwen3.7-plus-2026-05-26" {
		t.Fatalf("keep-request names request=%q actual=%q", keepRequest.RequestModelName, keepRequest.ActualModelName)
	}
	var keepActual Log
	if err := db.First(&keepActual, "id = ?", "keep-actual").Error; err != nil {
		t.Fatalf("load keep-actual: %v", err)
	}
	if keepActual.RequestModelName != "gpt-5" || keepActual.ActualModelName != "gpt-5-upstream" {
		t.Fatalf("keep-actual names request=%q actual=%q", keepActual.RequestModelName, keepActual.ActualModelName)
	}
	var blank Log
	if err := db.First(&blank, "id = ?", "blank-model").Error; err != nil {
		t.Fatalf("load blank-model: %v", err)
	}
	if blank.RequestModelName != "" || blank.ActualModelName != "" {
		t.Fatalf("blank-model names request=%q actual=%q", blank.RequestModelName, blank.ActualModelName)
	}
}

func TestEnsureUserWalletAddressCaseInsensitiveUniqueCleansDuplicates(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE users (
			id char(36) PRIMARY KEY,
			username varchar(255),
			password varchar(255),
			wallet_address varchar(128),
			role int,
			status int,
			created_at bigint,
			updated_at bigint
		)
	`).Error; err != nil {
		t.Fatalf("create users table: %v", err)
	}
	rootWallets := config.RootWalletAddresses
	config.RootWalletAddresses = []string{"0xabcdefabcdefabcdefabcdefabcdefabcdefabcd"}
	t.Cleanup(func() {
		config.RootWalletAddresses = rootWallets
	})

	users := []User{
		{
			Id:            "root-user",
			Username:      "root_user",
			Password:      "password",
			WalletAddress: stringPtr(" 0xABCDEFabcdefABCDEFabcdefABCDEFabcdefABCD "),
			Role:          RoleCommonUser,
			Status:        UserStatusEnabled,
			CreatedAt:     5,
		},
		{
			Id:            "enabled-user",
			Username:      "enabled_user",
			Password:      "password",
			WalletAddress: stringPtr("0xabcdefabcdefabcdefabcdefabcdefabcdefabcd"),
			Role:          RoleCommonUser,
			Status:        UserStatusEnabled,
			CreatedAt:     10,
		},
		{
			Id:            "disabled-user",
			Username:      "disabled_user",
			Password:      "password",
			WalletAddress: stringPtr("0xABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCD"),
			Role:          RoleCommonUser,
			Status:        UserStatusDisabled,
			CreatedAt:     15,
		},
		{
			Id:            "single-user",
			Username:      "single_user",
			Password:      "password",
			WalletAddress: stringPtr(" 0x1111111111111111111111111111111111111111 "),
			Role:          RoleCommonUser,
			Status:        UserStatusEnabled,
			CreatedAt:     40,
		},
	}
	for _, user := range users {
		walletAddress := any(nil)
		if user.WalletAddress != nil {
			walletAddress = *user.WalletAddress
		}
		if err := db.Table("users").Create(map[string]any{
			"id":             user.Id,
			"username":       user.Username,
			"password":       user.Password,
			"wallet_address": walletAddress,
			"role":           user.Role,
			"status":         user.Status,
			"created_at":     user.CreatedAt,
			"updated_at":     user.UpdatedAt,
		}).Error; err != nil {
			t.Fatalf("create user %s: %v", user.Id, err)
		}
	}

	if err := ensureUserWalletAddressCaseInsensitiveUniqueWithDB(db); err != nil {
		t.Fatalf("ensure wallet uniqueness: %v", err)
	}

	var root User
	if err := db.First(&root, "id = ?", "root-user").Error; err != nil {
		t.Fatalf("load root user: %v", err)
	}
	if root.WalletAddress == nil || *root.WalletAddress != "0xabcdefabcdefabcdefabcdefabcdefabcdefabcd" {
		t.Fatalf("root wallet=%v, want normalized keeper wallet", root.WalletAddress)
	}
	for _, id := range []string{"enabled-user", "disabled-user"} {
		var duplicate User
		if err := db.First(&duplicate, "id = ?", id).Error; err != nil {
			t.Fatalf("load duplicate %s: %v", id, err)
		}
		if duplicate.WalletAddress != nil {
			t.Fatalf("duplicate %s wallet=%v, want nil", id, *duplicate.WalletAddress)
		}
	}
	var single User
	if err := db.First(&single, "id = ?", "single-user").Error; err != nil {
		t.Fatalf("load single user: %v", err)
	}
	if single.WalletAddress == nil || *single.WalletAddress != "0x1111111111111111111111111111111111111111" {
		t.Fatalf("single wallet=%v, want normalized", single.WalletAddress)
	}
	var auditCount int64
	if err := db.Model(&WalletAddressCleanupAuditLog{}).Count(&auditCount).Error; err != nil {
		t.Fatalf("count audit logs: %v", err)
	}
	if auditCount != 2 {
		t.Fatalf("audit count=%d, want 2", auditCount)
	}
}

func TestRemoveDefaultUserGroupAndLegacyBalanceSourcesWithDB(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(
		&Option{},
		&User{},
		&GroupCatalog{},
		&TopupOrder{},
		&UserBalanceLot{},
		&UserBalanceLotTransaction{},
		&Redemption{},
	); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := db.Create(&Option{Key: "DefaultUserGroup", Value: "group-1"}).Error; err != nil {
		t.Fatalf("create option: %v", err)
	}
	if err := db.Create(&GroupCatalog{Id: "group-1", Name: "Group 1", Enabled: true}).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := db.Create(&User{Id: "user-1", Username: "user-1", Group: "group-1", Status: UserStatusEnabled}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	lot := UserBalanceLot{
		Id:              "lot-1",
		UserID:          "user-1",
		SourceType:      "legacy_migration",
		SourceID:        "legacy-source-1",
		TotalAmount:     1000,
		UsedAmount:      200,
		RemainingAmount: 800,
		Status:          UserBalanceLotStatusActive,
		GrantedAt:       100,
		CreatedAt:       90,
	}
	if err := db.Create(&lot).Error; err != nil {
		t.Fatalf("create lot: %v", err)
	}
	tx := UserBalanceLotTransaction{
		Id:                 "tx-1",
		UserID:             "user-1",
		LotID:              "lot-1",
		SourceType:         "legacy_migration",
		SourceID:           "legacy-source-1",
		TxType:             UserBalanceLotTxTypeCredit,
		DeltaAmount:        1000,
		LotRemainingBefore: 0,
		LotRemainingAfter:  1000,
		OccurredAt:         100,
	}
	if err := db.Create(&tx).Error; err != nil {
		t.Fatalf("create transaction: %v", err)
	}

	if err := removeDefaultUserGroupAndLegacyBalanceSourcesWithDB(db); err != nil {
		t.Fatalf("remove legacy sources: %v", err)
	}

	optionCount := int64(0)
	if err := db.Model(&Option{}).Where("key = ?", "DefaultUserGroup").Count(&optionCount).Error; err != nil {
		t.Fatalf("count option: %v", err)
	}
	if optionCount != 0 {
		t.Fatalf("DefaultUserGroup option count=%d, want 0", optionCount)
	}
	migratedLot := UserBalanceLot{}
	if err := db.First(&migratedLot, "id = ?", "lot-1").Error; err != nil {
		t.Fatalf("load migrated lot: %v", err)
	}
	if migratedLot.SourceType != UserBalanceLotSourceTopup {
		t.Fatalf("lot source_type=%q, want %q", migratedLot.SourceType, UserBalanceLotSourceTopup)
	}
	if migratedLot.SourceID == "" || migratedLot.SourceID == "legacy-source-1" {
		t.Fatalf("lot source_id=%q, want generated topup order id", migratedLot.SourceID)
	}
	order := TopupOrder{}
	if err := db.First(&order, "id = ?", migratedLot.SourceID).Error; err != nil {
		t.Fatalf("load migration order: %v", err)
	}
	if order.BusinessType != TopupOrderBusinessBalance || order.Status != TopupOrderStatusFulfilled {
		t.Fatalf("order business/status=%q/%q, want balance fulfilled", order.BusinessType, order.Status)
	}
	if order.GroupID != "group-1" {
		t.Fatalf("order group_id=%q, want group-1", order.GroupID)
	}
	if order.CreditOrigin != TopupOrderCreditOriginReconcile {
		t.Fatalf("order credit_origin=%q, want %q", order.CreditOrigin, TopupOrderCreditOriginReconcile)
	}
	migratedTx := UserBalanceLotTransaction{}
	if err := db.First(&migratedTx, "id = ?", "tx-1").Error; err != nil {
		t.Fatalf("load migrated transaction: %v", err)
	}
	if migratedTx.SourceType != UserBalanceLotSourceTopup || migratedTx.SourceID != migratedLot.SourceID {
		t.Fatalf("tx source=%q/%q, want topup/%q", migratedTx.SourceType, migratedTx.SourceID, migratedLot.SourceID)
	}
}

func TestMigrateBalanceCreditOriginsReconcilesLegacyUserQuotaAsGiftLots(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(
		&User{},
		&GroupCatalog{},
		&TopupOrder{},
		&UserBalanceLot{},
		&UserBalanceLotTransaction{},
		&Redemption{},
	); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := db.Exec("ALTER TABLE users ADD COLUMN quota bigint DEFAULT 0").Error; err != nil {
		t.Fatalf("add legacy quota column: %v", err)
	}
	if err := db.Create(&GroupCatalog{Id: "group-legacy", Name: "Legacy Group", Enabled: true}).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := db.Create(&User{Id: "user-legacy", Username: "legacy", Group: "group-legacy"}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := db.Exec("UPDATE users SET quota = ? WHERE id = ?", 100, "user-legacy").Error; err != nil {
		t.Fatalf("set legacy quota: %v", err)
	}
	existingOrder := TopupOrder{
		Id:            "order-existing",
		UserID:        "user-legacy",
		Username:      "legacy",
		Status:        TopupOrderStatusFulfilled,
		Source:        TopupOrderSourceTopUpAPI,
		ProviderName:  "admin",
		TransactionID: "existing-admin-order",
		BusinessType:  TopupOrderBusinessBalance,
		OperationType: TopupOrderOperationTopup,
		CreditOrigin:  TopupOrderCreditOriginAdmin,
		Title:         "existing admin balance",
		Quota:         40,
		CreatedAt:     100,
		UpdatedAt:     100,
	}
	if err := db.Create(&existingOrder).Error; err != nil {
		t.Fatalf("create existing order: %v", err)
	}
	if _, _, err := CreditUserBalanceLotWithDB(db, UserBalanceLotCreditInput{
		UserID:      "user-legacy",
		SourceType:  UserBalanceLotSourceTopup,
		SourceID:    existingOrder.Id,
		TotalAmount: 40,
		GrantedAt:   100,
		ExpiresAt:   0,
	}); err != nil {
		t.Fatalf("credit existing lot: %v", err)
	}

	if err := migrateBalanceCreditOriginsWithDB(db); err != nil {
		t.Fatalf("migrate balance origins: %v", err)
	}
	if err := migrateBalanceCreditOriginsWithDB(db); err != nil {
		t.Fatalf("migrate balance origins second run: %v", err)
	}

	var reconcileOrders []TopupOrder
	if err := db.Where("transaction_id = ?", "balance-reconciliation-user-legacy").Find(&reconcileOrders).Error; err != nil {
		t.Fatalf("find reconcile orders: %v", err)
	}
	if len(reconcileOrders) != 1 {
		t.Fatalf("reconcile order count=%d, want 1", len(reconcileOrders))
	}
	if reconcileOrders[0].CreditOrigin != TopupOrderCreditOriginReconcile {
		t.Fatalf("reconcile credit_origin=%q, want %q", reconcileOrders[0].CreditOrigin, TopupOrderCreditOriginReconcile)
	}
	if reconcileOrders[0].Quota != 60 {
		t.Fatalf("reconcile quota=%d, want 60", reconcileOrders[0].Quota)
	}
	if reconcileOrders[0].GroupID != "group-legacy" {
		t.Fatalf("reconcile group_id=%q, want group-legacy", reconcileOrders[0].GroupID)
	}
	var lots []UserBalanceLot
	if err := db.Where("source_type = ? AND source_id = ?", UserBalanceLotSourceTopup, reconcileOrders[0].Id).Find(&lots).Error; err != nil {
		t.Fatalf("find reconcile lots: %v", err)
	}
	if len(lots) != 1 {
		t.Fatalf("reconcile lot count=%d, want 1", len(lots))
	}
	if lots[0].RemainingAmount != 60 || lots[0].Status != UserBalanceLotStatusActive {
		t.Fatalf("reconcile lot remaining/status=%d/%q, want 60/%q", lots[0].RemainingAmount, lots[0].Status, UserBalanceLotStatusActive)
	}
	groupBalance, err := GetEffectiveUserBalanceAmountForGroupWithDB(db, "user-legacy", "group-legacy", 200)
	if err != nil {
		t.Fatalf("get group balance: %v", err)
	}
	if groupBalance != 60 {
		t.Fatalf("group balance=%d, want 60", groupBalance)
	}
}

func TestBackfillReconciliationBalanceOrderGroupsWithDB(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(
		&User{},
		&GroupCatalog{},
		&TopupOrder{},
		&UserBalanceLot{},
		&UserBalanceLotTransaction{},
		&Redemption{},
	); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := db.Create(&GroupCatalog{Id: "group-backfill", Name: "Backfill Group", Enabled: true}).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := db.Create(&User{Id: "user-backfill", Username: "backfill", Group: "group-backfill"}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	order := TopupOrder{
		Id:            "order-backfill",
		UserID:        "user-backfill",
		Username:      "backfill",
		Status:        TopupOrderStatusFulfilled,
		Source:        TopupOrderSourceTopUpAPI,
		ProviderName:  "migration",
		TransactionID: "balance-reconciliation-user-backfill",
		BusinessType:  TopupOrderBusinessBalance,
		OperationType: TopupOrderOperationTopup,
		CreditOrigin:  TopupOrderCreditOriginReconcile,
		Title:         "系统补录赠送余额",
		Quota:         75,
		CreatedAt:     100,
		UpdatedAt:     100,
	}
	if err := db.Create(&order).Error; err != nil {
		t.Fatalf("create order: %v", err)
	}
	if _, _, err := CreditUserBalanceLotWithDB(db, UserBalanceLotCreditInput{
		UserID:      "user-backfill",
		SourceType:  UserBalanceLotSourceTopup,
		SourceID:    order.Id,
		TotalAmount: 75,
		GrantedAt:   100,
		ExpiresAt:   0,
	}); err != nil {
		t.Fatalf("credit lot: %v", err)
	}

	before, err := GetEffectiveUserBalanceAmountForGroupWithDB(db, "user-backfill", "group-backfill", 200)
	if err != nil {
		t.Fatalf("get balance before backfill: %v", err)
	}
	if before != 0 {
		t.Fatalf("group balance before backfill=%d, want 0", before)
	}
	if err := backfillReconciliationBalanceOrderGroupsWithDB(db); err != nil {
		t.Fatalf("backfill order groups: %v", err)
	}

	migratedOrder := TopupOrder{}
	if err := db.First(&migratedOrder, "id = ?", order.Id).Error; err != nil {
		t.Fatalf("load migrated order: %v", err)
	}
	if migratedOrder.GroupID != "group-backfill" {
		t.Fatalf("migrated group_id=%q, want group-backfill", migratedOrder.GroupID)
	}
	after, err := GetEffectiveUserBalanceAmountForGroupWithDB(db, "user-backfill", "group-backfill", 200)
	if err != nil {
		t.Fatalf("get balance after backfill: %v", err)
	}
	if after != 75 {
		t.Fatalf("group balance after backfill=%d, want 75", after)
	}
}

func TestRemoveAutomaticChannelToggleOptionsWithDB(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&Option{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := db.Create(&Option{Key: "AutomaticDisableChannelEnabled", Value: "true"}).Error; err != nil {
		t.Fatalf("create deprecated option: %v", err)
	}
	if err := db.Create(&Option{Key: "AutomaticEnableChannelEnabled", Value: "true"}).Error; err != nil {
		t.Fatalf("create deprecated option: %v", err)
	}
	if err := db.Create(&Option{Key: "ChannelDisableThreshold", Value: "5"}).Error; err != nil {
		t.Fatalf("create retained option: %v", err)
	}

	if err := removeAutomaticChannelToggleOptionsWithDB(db); err != nil {
		t.Fatalf("remove deprecated options: %v", err)
	}

	var removedCount int64
	if err := db.Model(&Option{}).Where("key IN ?", []string{"AutomaticDisableChannelEnabled", "AutomaticEnableChannelEnabled"}).Count(&removedCount).Error; err != nil {
		t.Fatalf("count removed options: %v", err)
	}
	if removedCount != 0 {
		t.Fatalf("deprecated automatic channel option count=%d, want 0", removedCount)
	}
	var retainedCount int64
	if err := db.Model(&Option{}).Where("key = ?", "ChannelDisableThreshold").Count(&retainedCount).Error; err != nil {
		t.Fatalf("count retained option: %v", err)
	}
	if retainedCount != 1 {
		t.Fatalf("ChannelDisableThreshold option count=%d, want 1", retainedCount)
	}
}

func TestSelectWalletAddressDuplicateKeeperPrefersEnabledOldest(t *testing.T) {
	got := selectWalletAddressDuplicateKeeper([]walletAddressCleanupCandidate{
		{ID: "disabled-oldest", WalletAddress: "0x2222222222222222222222222222222222222222", Status: UserStatusDisabled, CreatedAt: 1},
		{ID: "enabled-newest", WalletAddress: "0x2222222222222222222222222222222222222222", Status: UserStatusEnabled, CreatedAt: 20},
		{ID: "enabled-oldest", WalletAddress: "0x2222222222222222222222222222222222222222", Status: UserStatusEnabled, CreatedAt: 10},
	})
	if got.ID != "enabled-oldest" {
		t.Fatalf("keeper=%s, want enabled-oldest", got.ID)
	}
}

func TestSelectWalletAddressDuplicateKeeperBreaksRootAddressTiesByStatusThenOldest(t *testing.T) {
	rootWallets := config.RootWalletAddresses
	config.RootWalletAddresses = []string{"0x3333333333333333333333333333333333333333"}
	t.Cleanup(func() {
		config.RootWalletAddresses = rootWallets
	})

	got := selectWalletAddressDuplicateKeeper([]walletAddressCleanupCandidate{
		{ID: "disabled-oldest", WalletAddress: "0x3333333333333333333333333333333333333333", Status: UserStatusDisabled, CreatedAt: 1},
		{ID: "enabled-newest", WalletAddress: "0x3333333333333333333333333333333333333333", Status: UserStatusEnabled, CreatedAt: 20},
		{ID: "enabled-oldest", WalletAddress: "0x3333333333333333333333333333333333333333", Status: UserStatusEnabled, CreatedAt: 10},
	})
	if got.ID != "enabled-oldest" {
		t.Fatalf("keeper=%s, want enabled-oldest when all rows have configured root wallet address", got.ID)
	}
}

func stringPtr(value string) *string {
	return &value
}
