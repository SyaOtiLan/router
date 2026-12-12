package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yeying-community/router/common/helper"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/common/random"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	migrationScopeMain = "main"
	migrationScopeLog  = "log"
)

var (
	allProviderMigrationCatalogProviders = []string{
		"anthropic",
		"baidu",
		"cohere",
		"deepseek",
		"google",
		"hunyuan",
		"minimax",
		"mistral",
		"openai",
		"qwen",
		"stepfun",
		"volcengine",
		"xai",
		"zhipu",
	}
	openAIAndXAIProviderMigrationCatalogProviders  = []string{"openai", "xai"}
	googleAndQwenProviderMigrationCatalogProviders = []string{"google", "qwen"}
)

// SchemaMigration records Flyway-style versioned migrations.
type SchemaMigration struct {
	Scope       string `gorm:"primaryKey;type:varchar(32)"`
	Version     string `gorm:"primaryKey;type:varchar(128)"`
	Description string `gorm:"type:varchar(255);default:''"`
	AppliedAt   int64  `gorm:"index"`
}

func (SchemaMigration) TableName() string {
	return "schema_migrations"
}

type versionedMigration struct {
	Version     string
	Description string
	Up          func(tx *gorm.DB) error
}

func restoreCompletedChannelModelTestOperationsWithDB(db *gorm.DB) error {
	rows := make([]AsyncTask, 0)
	if err := db.
		Where("type = ? AND status = ? AND COALESCE(result, '') <> ''", AsyncTaskTypeChannelModelTest, AsyncTaskStatusFailed).
		Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		status, _, ok := ResolveAsyncTaskBusinessOutcome(row.Type, row.Result)
		if !ok || status != AsyncTaskStatusSucceeded {
			continue
		}
		if err := db.Model(&AsyncTask{}).
			Where("id = ?", row.Id).
			Updates(map[string]any{
				"status":        AsyncTaskStatusSucceeded,
				"error_message": "",
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

func renameTableIfNeeded(tx *gorm.DB, legacyName, targetName string) error {
	legacyExists := tx.Migrator().HasTable(legacyName)
	targetExists := tx.Migrator().HasTable(targetName)
	if legacyExists && targetExists {
		return fmt.Errorf("cannot rename table %s to %s: both tables exist", legacyName, targetName)
	}
	if !legacyExists {
		return nil
	}
	return tx.Migrator().RenameTable(legacyName, targetName)
}

func renameIndexIfNeeded(tx *gorm.DB, tableName, legacyName, targetName string) error {
	legacyExists := tx.Migrator().HasIndex(tableName, legacyName)
	targetExists := tx.Migrator().HasIndex(tableName, targetName)
	if legacyExists && targetExists {
		return fmt.Errorf("cannot rename index %s to %s on %s: both indexes exist", legacyName, targetName, tableName)
	}
	if !legacyExists {
		return nil
	}
	return tx.Migrator().RenameIndex(tableName, legacyName, targetName)
}

func renameChannelPersistenceTables(tx *gorm.DB) error {
	for _, pair := range [][2]string{
		{"channels", "platform_channels"},
		{"personal_provider_connections", PersonalChannelsTableName},
		{"personal_model_routes", PersonalChannelModelRoutesTableName},
	} {
		if err := renameTableIfNeeded(tx, pair[0], pair[1]); err != nil {
			return err
		}
	}
	for _, pair := range [][3]string{
		{"platform_channels", "idx_channels_protocol", "idx_platform_channels_protocol"},
		{"platform_channels", "idx_channels_status", "idx_platform_channels_status"},
		{"platform_channels", "idx_channels_created_time", "idx_platform_channels_created_time"},
		{"platform_channels", "idx_channels_updated_at", "idx_platform_channels_updated_at"},
		{"platform_channels", "idx_channels_name", "idx_platform_channels_name"},
		{"personal_channels", "idx_personal_provider_user_name", "idx_personal_channel_user_name"},
		{"personal_channels", "idx_personal_provider_connections_user_id", "idx_personal_channels_user_id"},
		{"personal_channels", "idx_personal_provider_connections_priority", "idx_personal_channels_priority"},
		{"personal_channels", "idx_personal_provider_connections_status", "idx_personal_channels_status"},
		{"personal_channels", "idx_personal_provider_connections_created_at", "idx_personal_channels_created_at"},
		{"personal_channels", "idx_personal_provider_connections_updated_at", "idx_personal_channels_updated_at"},
	} {
		if err := renameIndexIfNeeded(tx, pair[0], pair[1], pair[2]); err != nil {
			return err
		}
	}
	return nil
}

func mainVersionedMigrations() []versionedMigration {
	return []versionedMigration{
		{
			Version:     "202612071200_channel_probe_observations",
			Description: "persist idempotent five-minute channel health probe observations",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelProbeObservation{}, &ChannelModelAvailability{})
			},
		},
		{
			Version:     "202612011000_channel_circuit_breaker_recovery_target",
			Description: "persist normalized insufficient-balance recovery target and probe state",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelCircuitBreakerState{}, &ChannelCircuitBreakerEvent{})
			},
		},
		{
			Version:     "202611151200_explicit_channel_persistence_names",
			Description: "rename legacy platform and personal channel tables without copying records",
			Up: func(tx *gorm.DB) error {
				return renameChannelPersistenceTables(tx)
			},
		},
		{
			Version:     "202611151000_token_group_route_order",
			Description: "persist user-managed token group route order without changing relay routing",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&TokenGroupRoute{})
			},
		},
		{
			Version:     "202610241330_channel_model_tests_are_verifications",
			Description: "stop treating channel model verification as an asynchronous system task",
			Up: func(tx *gorm.DB) error {
				if !tx.Migrator().HasTable(&AsyncTask{}) {
					return nil
				}
				return tx.Model(&AsyncTask{}).
					Where("type = ? AND status IN ?", AsyncTaskTypeChannelModelTest, []string{AsyncTaskStatusPending, AsyncTaskStatusRunning}).
					Updates(map[string]any{
						"status":        AsyncTaskStatusCanceled,
						"finished_at":   helper.GetTimestamp(),
						"error_message": "已迁移到渠道验证记录，不再作为系统任务执行",
					}).Error
			},
		},
		{
			Version:     "202610241300_channel_supply_bindings",
			Description: "link publisher services to personal channels and add operator-managed community supply group bindings",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PublisherService{}, &GroupSupplyBinding{})
			},
		},
		{
			Version:     "202609231030_personal_provider_routing",
			Description: "add encrypted personal provider connections, model route rules, and token route policy",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PersonalChannel{}, &PersonalChannelModelRoute{}, &Token{}, &Log{})
			},
		},
		{
			Version:     "202609291130_personal_provider_connection_health",
			Description: "add personal provider connection verification health fields",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PersonalChannel{})
			},
		},
		{
			Version:     "202610011000_open_model_supply_pilot",
			Description: "add reviewed publishers, independently configured model services, offers, and audit logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(
					&Publisher{},
					&PublisherService{},
					&PublisherServiceModel{},
					&ServiceOffer{},
					&PublisherAuditLog{},
				)
			},
		},
		{
			Version:     "202610011100_publisher_offer_settlements",
			Description: "add immutable community offer settlement snapshots and publisher payable facts",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PublisherOfferSettlement{})
			},
		},
		{
			Version:     "202610011200_community_offer_model_routes",
			Description: "add explicit consumer model routes for reviewed public community offers",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&CommunityOfferModelRoute{})
			},
		},
		{
			Version:     "202610021000_publisher_settlement_deliveries",
			Description: "add durable cross-store delivery records for community publisher settlements",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PublisherSettlementDelivery{})
			},
		},
		{
			Version:     "202610021100_publisher_settlement_delivery_snapshots",
			Description: "freeze publisher service and commercial facts before settlement delivery",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PublisherSettlementDelivery{})
			},
		},
		{
			Version:     "202610031000_publisher_settlement_delivery_cancellation",
			Description: "record charged quota and manual compensation facts for stale settlement deliveries",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PublisherSettlementDelivery{})
			},
		},
		{
			Version:     "202610031100_publisher_settlement_delivery_charge_confirmation",
			Description: "separate planned community-offer quota from confirmed balance debit",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PublisherSettlementDelivery{})
			},
		},
		{
			Version:     "202610051000_publisher_settlement_delivery_exceptions",
			Description: "record and manually resolve cancellation contradictions without automatic financial changes",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&PublisherSettlementDelivery{})
			},
		},
		{
			Version:     "202608081100_identity_passkey_login",
			Description: "add wallet identity passkey PKCE login sessions",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&IdentityPasskeyLoginSession{}, &IdentityLoginSession{})
			},
		},
		{
			Version:     "202603122230_main_baseline_v30",
			Description: "baseline: create current main schema with user password-state flag, current task tables, and current provider data",
			Up: func(tx *gorm.DB) error {
				return runMainBaselineMigrationWithDB(tx)
			},
		},
		{
			Version:     "202603131030_openai_gpt51_provider_catalog",
			Description: "upsert openai provider migration rows for gpt-5.1 and gpt-5.1-codex pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202603131600_channel_test_artifacts",
			Description: "add persisted artifact metadata columns for channel model test downloads",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelTest{})
			},
		},
		{
			Version:     "202603131830_redemption_redeemed_by_user",
			Description: "add redeemed_by_user_id column for redemption detail tracking",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Redemption{})
			},
		},
		{
			Version:     "202603131930_fix_channel_test_task_status",
			Description: "mark unsupported channel model test tasks as failed",
			Up: func(tx *gorm.DB) error {
				rows := make([]AsyncTask, 0)
				if err := tx.
					Where("type = ? AND status = ?", AsyncTaskTypeChannelModelTest, AsyncTaskStatusSucceeded).
					Find(&rows).Error; err != nil {
					return err
				}
				for _, row := range rows {
					status, message, ok := ResolveAsyncTaskBusinessOutcome(row.Type, row.Result)
					if !ok || status == AsyncTaskStatusSucceeded {
						continue
					}
					if err := tx.Model(&AsyncTask{}).
						Where("id = ?", row.Id).
						Updates(map[string]any{
							"status":        status,
							"error_message": strings.TrimSpace(message),
						}).Error; err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202603151130_channel_model_endpoints",
			Description: "add channel model endpoint capability table and seed current endpoint rows",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelModelEndpoint{}); err != nil {
					return err
				}
				channelIDs := make([]string, 0)
				if err := tx.Model(&PlatformChannel{}).Distinct("id").Pluck("id", &channelIDs).Error; err != nil {
					return err
				}
				for _, channelID := range channelIDs {
					rows, err := listChannelModelRowsByChannelIDWithDB(tx, channelID)
					if err != nil {
						return err
					}
					if err := SyncChannelModelEndpointsWithDB(tx, channelID, rows); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202603201030_main_event_log_group_id",
			Description: "add group_id index column to event logs in main database",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202603201500_group_daily_quota_limits",
			Description: "add group daily quota limit columns and daily counter table",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&GroupCatalog{}); err != nil {
					return err
				}
				return tx.AutoMigrate(&GroupQuotaCounter{})
			},
		},
		{
			Version:     "202603202030_user_group_daily_quota_counters",
			Description: "switch group daily quota counters to user+group scoped counters",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&GroupQuotaCounter{})
			},
		},
		{
			Version:     "202603311200_user_daily_emergency_quota",
			Description: "add user daily quota and monthly emergency quota models, counters, and log fields",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&User{}, &UserQuotaCounter{}, &Log{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE users SET quota_reset_timezone = ? WHERE COALESCE(quota_reset_timezone, '') = ''",
					DefaultGroupQuotaResetTimezone,
				).Error
			},
		},
		{
			Version:     "202603311700_billing_currency_catalog",
			Description: "add billing currencies catalog and seed default USD/CNY yyc rates",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&BillingCurrency{}); err != nil {
					return err
				}
				return syncDefaultBillingCurrenciesWithDB(tx)
			},
		},
		{
			Version:     "202603311900_log_billing_snapshots",
			Description: "add billing snapshot fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202603312040_generic_quota_counters",
			Description: "migrate legacy daily quota tables to generic quota counter tables",
			Up: func(tx *gorm.DB) error {
				return migrateLegacyQuotaCountersToGenericWithDB(tx)
			},
		},
		{
			Version:     "202603312230_topup_orders",
			Description: "add persisted topup order table for external recharge redirects",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&TopupOrder{})
			},
		},
		{
			Version:     "202603312355_topup_order_callback_flow",
			Description: "add topup order callback fields and redemption linkage",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&TopupOrder{}, &Redemption{})
			},
		},
		{
			Version:     "202604081630_topup_plan_catalog",
			Description: "add persisted topup plan catalog and seed default plans",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&TopupPlan{}); err != nil {
					return err
				}
				return seedDefaultTopupPlansWithDB(tx)
			},
		},
		{
			Version:     "202604141130_channel_model_direct_endpoints",
			Description: "reseed channel model endpoint rows to direct upstream endpoints",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelModelEndpoint{}); err != nil {
					return err
				}
				channelIDs := make([]string, 0)
				if err := tx.Model(&PlatformChannel{}).Distinct("id").Pluck("id", &channelIDs).Error; err != nil {
					return err
				}
				for _, channelID := range normalizeTrimmedValuesPreserveOrder(channelIDs) {
					channelProtocol, err := loadChannelProtocolByChannelIDWithDB(tx, channelID)
					if err != nil {
						return err
					}
					rows := make([]ChannelModel, 0)
					if err := tx.
						Where("channel_id = ?", channelID).
						Order("sort_order asc, model asc").
						Find(&rows).Error; err != nil {
						return err
					}
					for i := range rows {
						normalizeChannelModelRow(&rows[i])
						completeChannelModelRowDefaults(&rows[i], channelProtocol)
					}
					if err := SyncChannelModelEndpointsWithDB(tx, channelID, rows); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202604301030_channel_model_endpoint_policies",
			Description: "add channel model endpoint policy table for request compatibility rules",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModelEndpointPolicy{})
			},
		},
		{
			Version:     "202604011030_billing_currency_cny_decouple",
			Description: "decouple CNY yyc rate from system default linkage and switch legacy default source to manual",
			Up: func(tx *gorm.DB) error {
				return decoupleCNYYYCFromSystemDefaultWithDB(tx)
			},
		},
		{
			Version:     "202604011430_service_packages",
			Description: "add service package catalog and user package subscriptions",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ServicePackage{}, &UserPackageSubscription{})
			},
		},
		{
			Version:     "202604041030_service_package_sale_fields",
			Description: "add sale price and sale currency fields for service packages",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ServicePackage{})
			},
		},
		{
			Version:     "202604011630_drop_group_quota_columns",
			Description: "drop legacy group daily quota and timezone columns from groups table",
			Up: func(tx *gorm.DB) error {
				return dropLegacyGroupQuotaColumnsWithDB(tx)
			},
		},
		{
			Version:     "202604021730_channel_model_provider",
			Description: "add persisted provider field for channel model selection",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModel{})
			},
		},
		{
			Version:     "202604021930_group_created_at",
			Description: "add created_at column to groups and backfill existing rows from updated_at",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&GroupCatalog{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE groups SET created_at = COALESCE(NULLIF(updated_at, 0), ?) WHERE COALESCE(created_at, 0) = 0",
					helper.GetTimestamp(),
				).Error
			},
		},
		{
			Version:     "202604022030_provider_created_at",
			Description: "add created_at column to providers and backfill existing rows from updated_at",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&Provider{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE providers SET created_at = COALESCE(NULLIF(updated_at, 0), ?) WHERE COALESCE(created_at, 0) = 0",
					helper.GetTimestamp(),
				).Error
			},
		},
		{
			Version:     "202604022130_channel_updated_at",
			Description: "add updated_at column to channels and backfill existing rows from created_time",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&PlatformChannel{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE platform_channels SET updated_at = COALESCE(NULLIF(created_time, 0), ?) WHERE COALESCE(updated_at, 0) = 0",
					helper.GetTimestamp(),
				).Error
			},
		},
		{
			Version:     "202604022330_redemption_group_face_value",
			Description: "add redemption group binding and multi-unit face value fields",
			Up: func(tx *gorm.DB) error {
				return migrateRedemptionGroupFaceValueWithDB(tx)
			},
		},
		{
			Version:     "202604030010_redemption_default_group_backfill",
			Description: "backfill historical redemptions with the configured default user group",
			Up: func(tx *gorm.DB) error {
				return backfillRedemptionGroupWithDefaultGroupWithDB(tx)
			},
		},
		{
			Version:     "202604031030_service_package_created_at",
			Description: "add created_at column to service packages and backfill from updated_at",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ServicePackage{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE service_packages SET created_at = COALESCE(NULLIF(updated_at, 0), ?) WHERE COALESCE(created_at, 0) = 0",
					helper.GetTimestamp(),
				).Error
			},
		},
		{
			Version:     "202605191030_service_package_visibility",
			Description: "add package visibility scope and visible user mapping",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ServicePackage{}, &ServicePackageVisibleUser{}); err != nil {
					return err
				}
				if err := tx.Exec(
					"UPDATE service_packages SET visibility_scope = ? WHERE COALESCE(visibility_scope, '') = ''",
					ServicePackageVisibilityScopeAll,
				).Error; err != nil {
					return err
				}
				return nil
			},
		},
		{
			Version:     "202604031130_user_created_updated_at",
			Description: "add created_at and updated_at columns to users and backfill existing rows",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&User{}); err != nil {
					return err
				}
				now := helper.GetTimestamp()
				if err := tx.Exec(
					"UPDATE users SET created_at = ? WHERE COALESCE(created_at, 0) = 0",
					now,
				).Error; err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE users SET updated_at = COALESCE(NULLIF(created_at, 0), ?) WHERE COALESCE(updated_at, 0) = 0",
					now,
				).Error
			},
		},
		{
			Version:     "202604031500_log_billing_source",
			Description: "add billing source field to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202604031730_billing_currency_created_at",
			Description: "add created_at column to billing currencies and backfill existing rows from updated_at",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&BillingCurrency{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE billing_currencies SET created_at = COALESCE(NULLIF(updated_at, 0), ?) WHERE COALESCE(created_at, 0) = 0",
					helper.GetTimestamp(),
				).Error
			},
		},
		{
			Version:     "202604031930_fx_market_rates",
			Description: "add persisted fiat market rates and normalize legacy auto-managed yyc currency sources to manual",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&FXMarketRate{}); err != nil {
					return err
				}
				return normalizeBillingCurrencyAutoSourcesWithDB(tx)
			},
		},
		{
			Version:     "202604032130_billing_currency_yyc_default",
			Description: "seed default yyc currency row into billing currency catalog",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&BillingCurrency{}); err != nil {
					return err
				}
				return syncDefaultBillingCurrenciesWithDB(tx)
			},
		},
		{
			Version:     "202604032230_billing_currency_minor_unit_six",
			Description: "standardize billing currency minor_unit: yyc=0, fiat=6",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&BillingCurrency{}); err != nil {
					return err
				}
				return tx.Exec(
					`UPDATE billing_currencies
					 SET minor_unit = CASE
					   WHEN UPPER(TRIM(code)) = 'YYC' THEN 0
					   ELSE 6
					 END
					 WHERE COALESCE(minor_unit, -1) <> CASE
					   WHEN UPPER(TRIM(code)) = 'YYC' THEN 0
					   ELSE 6
					 END`,
				).Error
			},
		},
		{
			Version:     "202604041200_package_emergency_quota_columns",
			Description: "migrate monthly_emergency_quota_limit columns to package_emergency_quota_limit and drop legacy columns",
			Up: func(tx *gorm.DB) error {
				return migratePackageEmergencyQuotaColumnsWithDB(tx)
			},
		},
		{
			Version:     "202604042200_topup_order_business_type",
			Description: "ensure topup order business_type column exists and backfill historical rows",
			Up: func(tx *gorm.DB) error {
				return ensureTopupOrderBusinessTypeWithDB(tx)
			},
		},
		{
			Version:     "202604071030_anthropic_claude46_provider_catalog",
			Description: "upsert anthropic provider migration rows for claude 4.6/4.5/3.5 pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "anthropic")
			},
		},
		{
			Version:     "202604301100_anthropic_claude47_provider_catalog",
			Description: "upsert anthropic provider migration rows for claude opus 4.7 pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "anthropic")
			},
		},
		{
			Version:     "202604301230_openai_gpt54mini_provider_catalog",
			Description: "upsert openai provider migration rows for gpt-5.4-mini pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202604071800_package_emergency_counter_type",
			Description: "rename user quota counter type monthly_emergency to package_emergency",
			Up: func(tx *gorm.DB) error {
				return migrateUserQuotaCounterTypePackageEmergencyWithDB(tx)
			},
		},
		{
			Version:     "202604091100_topup_order_operation_type",
			Description: "add topup order operation_type and backfill package purchases to new_purchase",
			Up: func(tx *gorm.DB) error {
				return ensureTopupOrderOperationTypeWithDB(tx)
			},
		},
		{
			Version:     "202604101600_drop_legacy_reward_option_keys",
			Description: "remove legacy reward option keys from system settings",
			Up: func(tx *gorm.DB) error {
				return tx.Exec(
					"DELETE FROM system_settings WHERE key IN ?",
					[]string{"QuotaForNewUser", "QuotaForInviter", "QuotaForInvitee"},
				).Error
			},
		},
		{
			Version:     "202604131130_topup_validity_balance_lots",
			Description: "add topup plan validity and per-credit user balance lots",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&TopupPlan{}, &TopupOrder{}, &UserBalanceLot{})
			},
		},
		{
			Version:     "202604131930_balance_lot_transactions",
			Description: "add user balance lot transaction ledger table",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&UserBalanceLotTransaction{})
			},
		},
		{
			Version:     "202604132230_redemption_validity_fields",
			Description: "add redemption code validity and redeemed credit validity fields",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Redemption{})
			},
		},
		{
			Version:     "202604141030_drop_user_quota_snapshot_columns",
			Description: "drop legacy users daily/package emergency snapshot columns",
			Up: func(tx *gorm.DB) error {
				return dropLegacyUserQuotaSnapshotColumnsWithDB(tx)
			},
		},
		{
			Version:     "202604151130_channel_test_is_stream",
			Description: "add is_stream flag to channel model test results",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelTest{})
			},
		},
		{
			Version:     "202604151900_drop_channel_model_stream_only",
			Description: "drop legacy is_stream_only column from channel models",
			Up: func(tx *gorm.DB) error {
				return dropChannelModelStreamOnlyWithDB(tx)
			},
		},
		{
			Version:     "202604161230_group_model_providers",
			Description: "add canonical group_model_providers table and backfill provider mapping from current runtime group model routes",
			Up: func(tx *gorm.DB) error {
				return migrateGroupModelProvidersWithDB(tx)
			},
		},
		{
			Version:     "202604161700_channel_model_provider_catalog_backfill",
			Description: "rebuild channel model provider from provider data unique matches and resync group model provider mapping",
			Up: func(tx *gorm.DB) error {
				return backfillChannelModelProviderFromProviderModelsWithDB(tx)
			},
		},
		{
			Version:     "202604161830_channel_model_provider_catalog_reconcile",
			Description: "reconcile channel/group model provider mappings strictly from provider data unique matches",
			Up: func(tx *gorm.DB) error {
				return backfillChannelModelProviderFromProviderModelsWithDB(tx)
			},
		},
		{
			Version:     "202604181030_drop_topup_redemption_link_columns",
			Description: "drop historical topup/redemption mutual reference columns",
			Up: func(tx *gorm.DB) error {
				return dropTopupRedemptionLinkColumnsWithDB(tx)
			},
		},
		{
			Version:     "202604221030_topup_plan_public_visible",
			Description: "add topup plan public visibility flag for user-side plan exposure control",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&TopupPlan{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE topup_plans SET public_visible = TRUE WHERE public_visible IS NULL",
				).Error
			},
		},
		{
			Version:     "202604251130_openai_gpt55_provider_catalog",
			Description: "upsert openai provider migration rows for gpt-5.5 pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202605051230_openai_gpt_image_2_provider_catalog",
			Description: "upsert openai provider migration rows for gpt-image-2 pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202605091200_openai_realtime_2_provider_catalog",
			Description: "upsert openai provider migration rows for gpt-realtime-2 and gpt-realtime-1.5 pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202605091330_openai_realtime_endpoint_candidates",
			Description: "upsert openai realtime provider endpoint candidates",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202605101230_log_billing_observability",
			Description: "add billing observability fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202605101650_channel_model_price_components",
			Description: "add channel-level model price component overrides",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModelPriceComponent{})
			},
		},
		{
			Version:     "202605041030_provider_model_supported_endpoints",
			Description: "add provider model supported endpoints as channel endpoint candidates",
			Up: func(tx *gorm.DB) error {
				if err := upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...); err != nil {
					return err
				}
				channelIDs := make([]string, 0)
				if err := tx.Model(&PlatformChannel{}).Distinct("id").Pluck("id", &channelIDs).Error; err != nil {
					return err
				}
				for _, channelID := range channelIDs {
					rows, err := listChannelModelRowsByChannelIDWithDB(tx, channelID)
					if err != nil {
						return err
					}
					if err := SyncChannelModelEndpointsWithDB(tx, channelID, rows); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202605051030_openai_text_model_endpoint_candidates",
			Description: "backfill openai text provider models with responses and chat completion endpoint candidates",
			Up: func(tx *gorm.DB) error {
				if err := upsertProviderMigrationProvidersWithDB(tx, "openai"); err != nil {
					return err
				}
				return backfillOpenAITextProviderModelEndpointCandidatesWithDB(tx)
			},
		},
		{
			Version:     "202605051130_drop_provider_model_capabilities",
			Description: "drop provider model capabilities column in favor of model type",
			Up: func(tx *gorm.DB) error {
				return dropProviderModelCapabilitiesWithDB(tx)
			},
		},
		{
			Version:     "202605051330_repair_openai_text_model_endpoint_candidates",
			Description: "repair openai text provider model endpoint candidates to include responses and chat completions",
			Up: func(tx *gorm.DB) error {
				return backfillOpenAITextProviderModelEndpointCandidatesWithDB(tx)
			},
		},
		{
			Version:     "202605061700_channel_endpoint_policy_template_key",
			Description: "add template key column to channel endpoint policies",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModelEndpointPolicy{})
			},
		},
		{
			Version:     "202605061830_drop_legacy_and_reject_endpoint_policies",
			Description: "delete deprecated drop_fields and reject_unsupported_input endpoint policies",
			Up: func(tx *gorm.DB) error {
				if err := tx.Where("template_key IN ?", []string{
					"DROP_LEGACY_PENALTIES",
					"REJECT_ANTHROPIC_IMAGE_URL",
				}).Delete(&ChannelModelEndpointPolicy{}).Error; err != nil {
					return err
				}
				return tx.Where(
					"request_policy LIKE ? OR request_policy LIKE ?",
					"%\"type\":\"drop_fields\"%",
					"%\"type\":\"reject_unsupported_input\"%",
				).Delete(&ChannelModelEndpointPolicy{}).Error
			},
		},
		{
			Version:     "202605071030_group_channel_bindings",
			Description: "add canonical group channels table and backfill from current runtime group model routes",
			Up: func(tx *gorm.DB) error {
				return migrateGroupChannelsWithDB(tx)
			},
		},
		{
			Version:     "202605161130_rename_group_channel_bindings_to_group_channels",
			Description: "rename group channel bindings table to group channels",
			Up: func(tx *gorm.DB) error {
				return renameLegacyGroupChannelsTableWithDB(tx)
			},
		},
		{
			Version:     "202605071330_ability_provider_and_drop_group_model_providers",
			Description: "store provider on runtime group model routes, backfill from channel/provider datas, and drop group model providers table",
			Up: func(tx *gorm.DB) error {
				if err := backfillGroupModelChannelProviderFromChannelModelsWithDB(tx); err != nil {
					return err
				}
				return dropGroupModelProvidersTableWithDB(tx)
			},
		},
		{
			Version:     "202605071530_group_models",
			Description: "add canonical group models table and backfill from current runtime group model routes",
			Up: func(tx *gorm.DB) error {
				return migrateGroupModelsWithDB(tx)
			},
		},
		{
			Version:     "202605071700_group_model_routes",
			Description: "rename runtime group model channel table to group model routes",
			Up: func(tx *gorm.DB) error {
				return migrateGroupModelRoutesTableWithDB(tx)
			},
		},
		{
			Version:     "202605171900_group_model_channels",
			Description: "rename runtime group model routes table to group model channels",
			Up: func(tx *gorm.DB) error {
				return migrateGroupModelChannelsTableWithDB(tx)
			},
		},
		{
			Version:     "202605071830_channel_endpoint_policy_unique_index",
			Description: "add unique index for channel endpoint policy upsert key",
			Up: func(tx *gorm.DB) error {
				if err := tx.Exec(`
					CREATE UNIQUE INDEX IF NOT EXISTS uniq_channel_model_endpoint_policy
					ON channel_model_endpoint_policies (channel_id, model, endpoint)
				`).Error; err != nil {
					return err
				}
				return tx.AutoMigrate(&ChannelModelEndpointPolicy{})
			},
		},
		{
			Version:     "202605101700_channel_api_base_url_backfill",
			Description: "backfill channel config.api_base_url from legacy channels.base_url",
			Up: func(tx *gorm.DB) error {
				rows := make([]PlatformChannel, 0)
				if err := tx.Select("id", "base_url", "config").Find(&rows).Error; err != nil {
					return err
				}
				for _, row := range rows {
					legacyBaseURL := normalizeConfiguredBaseURL(row.GetBaseURL())
					if legacyBaseURL == "" {
						continue
					}
					cfg, err := row.LoadConfig()
					if err != nil {
						return err
					}
					if cfg.GetAPIBaseURL() != "" {
						continue
					}
					cfg.APIBaseURL = legacyBaseURL
					raw, err := json.Marshal(cfg)
					if err != nil {
						return err
					}
					if err := tx.Model(&PlatformChannel{}).
						Where("id = ?", row.Id).
						Update("config", strings.TrimSpace(string(raw))).Error; err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202605101900_channel_endpoint_base_url_table",
			Description: "move channel endpoint base urls from channel config into channel_model_endpoints.base_url",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelModelEndpoint{}); err != nil {
					return err
				}
				type legacyChannelConfig struct {
					Region            string            `json:"region,omitempty"`
					SK                string            `json:"sk,omitempty"`
					AK                string            `json:"ak,omitempty"`
					UserID            string            `json:"user_id,omitempty"`
					APIVersion        string            `json:"api_version,omitempty"`
					LibraryID         string            `json:"library_id,omitempty"`
					Plugin            string            `json:"plugin,omitempty"`
					APIBaseURL        string            `json:"api_base_url,omitempty"`
					EndpointBaseURLs  map[string]string `json:"endpoint_base_urls,omitempty"`
					VertexAIProjectID string            `json:"vertex_ai_project_id,omitempty"`
					VertexAIADC       string            `json:"vertex_ai_adc,omitempty"`
				}
				channels := make([]PlatformChannel, 0)
				if err := tx.Select("id", "config").Find(&channels).Error; err != nil {
					return err
				}
				for _, channel := range channels {
					if strings.TrimSpace(channel.Config) == "" {
						continue
					}
					cfg := legacyChannelConfig{}
					if err := json.Unmarshal([]byte(channel.Config), &cfg); err != nil {
						return err
					}
					if len(cfg.EndpointBaseURLs) == 0 {
						continue
					}
					rows, err := listChannelModelEndpointRowsByChannelIDWithDB(tx, channel.Id)
					if err != nil {
						return err
					}
					updated := false
					for i := range rows {
						if baseURL, ok := cfg.EndpointBaseURLs[NormalizeRequestedChannelModelEndpoint(rows[i].Endpoint)]; ok {
							normalizedBaseURL := normalizeConfiguredBaseURL(baseURL)
							if normalizedBaseURL != "" && normalizeConfiguredBaseURL(rows[i].BaseURL) != normalizedBaseURL {
								rows[i].BaseURL = normalizedBaseURL
								updated = true
							}
						}
					}
					if updated {
						if err := replaceChannelModelEndpointRowsWithDB(tx, channel.Id, rows); err != nil {
							return err
						}
					}
					cfg.EndpointBaseURLs = nil
					raw, err := json.Marshal(cfg)
					if err != nil {
						return err
					}
					if err := tx.Model(&PlatformChannel{}).
						Where("id = ?", channel.Id).
						Update("config", strings.TrimSpace(string(raw))).Error; err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202605102100_provider_model_descriptions",
			Description: "upsert provider model descriptions from migration data",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605111030_refresh_provider_model_descriptions_and_defaults",
			Description: "refresh provider model descriptions from official model catalogs and add newly tracked migration models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605111130_refresh_openai_and_xai_official_models",
			Description: "refresh openai and xai official model descriptions and add newly tracked openai video models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, openAIAndXAIProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605111210_refresh_retired_anthropic_model_descriptions",
			Description: "clear descriptions for retired anthropic models while keeping catalog rows for backward compatibility",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "anthropic")
			},
		},
		{
			Version:     "202605111330_refresh_retired_google_and_qwen_model_descriptions",
			Description: "clear descriptions for retired or stopped-updating google and qwen models while keeping catalog rows for backward compatibility",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, googleAndQwenProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605111430_provider_model_soft_delete_flag",
			Description: "add provider model soft delete flag and mark upstream-retired migration models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605111530_provider_model_official_status",
			Description: "add provider model official status and mark deprecated migration models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605141130_refresh_default_provider_model_pricing",
			Description: "upsert provider migration pricing for newly priced official models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605141330_refresh_component_based_provider_model_pricing",
			Description: "upsert component-based provider migration pricing for complex official models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605141430_refresh_tiered_provider_model_pricing",
			Description: "upsert tiered provider migration pricing details",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, allProviderMigrationCatalogProviders...)
			},
		},
		{
			Version:     "202605141530_refresh_google_multimodal_provider_model_pricing",
			Description: "upsert google multimodal provider migration pricing components",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "google")
			},
		},
		{
			Version:     "202605141630_refresh_minimax_provider_model_pricing",
			Description: "upsert minimax provider migration pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "minimax")
			},
		},
		{
			Version:     "202605141730_refresh_zhipu_provider_model_pricing",
			Description: "upsert zhipu provider migration pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "zhipu")
			},
		},
		{
			Version:     "202605141830_refresh_hunyuan_provider_model_pricing",
			Description: "upsert hunyuan provider migration pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "hunyuan")
			},
		},
		{
			Version:     "202605142030_add_volcengine_doubao_provider_catalog",
			Description: "upsert volcengine doubao provider migration models and pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "volcengine")
			},
		},
		{
			Version:     "202605142130_refresh_volcengine_doubao_thinking_pricing",
			Description: "upsert volcengine doubao thinking provider migration pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "volcengine")
			},
		},
		{
			Version:     "202605142230_add_embedding_model_type_and_volcengine_seed_embedding",
			Description: "upsert embedding model type support and volcengine seed embedding model",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "volcengine")
			},
		},
		{
			Version:     "202605151030_refresh_gpt_image2_endpoint_candidates",
			Description: "upsert openai gpt-image-2 provider endpoint candidates",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202605161200_channel_model_observation_facts",
			Description: "add channel model sync fact table and endpoint test fact table without mutating manual channel config",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModelSyncResult{}, &ChannelModelEndpointTestResult{})
			},
		},
		{
			Version:     "202605161330_channel_model_sync_results_returned_column",
			Description: "rename channel model sync result observed column to returned",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelModelSyncResult{}); err != nil {
					return err
				}
				if tx.Migrator().HasColumn(&ChannelModelSyncResult{}, "observed") && !tx.Migrator().HasColumn(&ChannelModelSyncResult{}, "returned") {
					if err := tx.Migrator().RenameColumn(&ChannelModelSyncResult{}, "observed", "returned"); err != nil {
						return err
					}
				}
				return tx.AutoMigrate(&ChannelModelSyncResult{})
			},
		},
		{
			Version:     "202605171930_backfill_channel_endpoint_test_results",
			Description: "backfill latest endpoint test facts from channel test history",
			Up: func(tx *gorm.DB) error {
				return BackfillChannelModelEndpointTestResultsFromChannelTestsWithDB(tx)
			},
		},
		{
			Version:     "202605191030_channel_billing_resources",
			Description: "add channel billing profile, snapshot, and action tables",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelBillingProfile{}, &ChannelBillingSnapshot{}, &ChannelBillingAction{})
			},
		},
		{
			Version:     "202605191230_channel_billing_snapshot_items",
			Description: "add channel billing snapshot item table and backfill explicit billing profiles",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelBillingSnapshotItem{}); err != nil {
					return err
				}
				rows := make([]PlatformChannel, 0)
				if err := tx.Find(&rows).Error; err != nil {
					return err
				}
				for _, row := range rows {
					if _, err := GetChannelBillingProfileByChannelIDWithDB(tx, row.Id); err == nil {
						continue
					} else if !errors.Is(err, gorm.ErrRecordNotFound) {
						return err
					}
					profile, ok := BuildChannelBillingProfileFromChannelConfig(&row)
					if !ok {
						continue
					}
					if _, err := SaveChannelBillingProfileWithDB(tx, profile); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202609161200_channel_provider_usage_ledger",
			Description: "add channel provider usage ledger and synchronization state tables",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelProviderUsageRecord{}, &ChannelProviderUsageSyncState{})
			},
		},
		{
			Version:     "202605191430_channel_billing_fetch_config_api_base_url",
			Description: "retired legacy billing fetch config backfill",
			Up: func(tx *gorm.DB) error {
				return nil
			},
		},
		{
			Version:     "202605200930_drop_channel_balance_columns",
			Description: "drop legacy channel balance columns",
			Up: func(tx *gorm.DB) error {
				if tx.Migrator().HasColumn(&PlatformChannel{}, "balance_updated_time") {
					if err := tx.Migrator().DropColumn(&PlatformChannel{}, "balance_updated_time"); err != nil {
						return err
					}
				}
				if tx.Migrator().HasColumn(&PlatformChannel{}, "balance") {
					if err := tx.Migrator().DropColumn(&PlatformChannel{}, "balance"); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202605201030_rename_channel_billing_task_and_capabilities",
			Description: "rename channel billing task type and billing capability values",
			Up: func(tx *gorm.DB) error {
				if err := tx.Model(&AsyncTask{}).
					Where("type = ?", "channel_refresh_balance").
					Update("type", AsyncTaskTypeChannelRefreshBilling).Error; err != nil {
					return err
				}
				if err := tx.Exec(
					"UPDATE "+AdminTasksTableName+
						" SET dedupe_key = REPLACE(dedupe_key, ?, ?), result = REPLACE(result, ?, ?)"+
						" WHERE dedupe_key LIKE ? OR result LIKE ?",
					"channel_refresh_balance:",
					AsyncTaskTypeChannelRefreshBilling+":",
					"\"balance_urls\":",
					"\"billing_request_urls\":",
					"channel_refresh_balance:%",
					"%\"balance_urls\":%",
				).Error; err != nil {
					return err
				}
				if err := tx.Exec(
					"UPDATE "+ChannelBillingProfilesTableName+
						" SET action_capabilities = REPLACE(REPLACE(action_capabilities, ?, ?), ?, ?)"+
						" WHERE action_capabilities LIKE ? OR action_capabilities LIKE ?",
					"refresh_balance",
					ChannelBillingCapabilityRefreshBilling,
					"manual_update_balance",
					ChannelBillingCapabilityManualUpdateSnapshot,
					"%refresh_balance%",
					"%manual_update_balance%",
				).Error; err != nil {
					return err
				}
				if err := tx.Model(&ChannelBillingAction{}).
					Where("action_type = ?", "manual_update_balance").
					Update("action_type", ChannelBillingActionTypeManualUpdateSnapshot).Error; err != nil {
					return err
				}
				return nil
			},
		},
		{
			Version:     "202605201130_rename_channel_billing_profile_columns",
			Description: "rename channel billing profile mode and config columns",
			Up: func(tx *gorm.DB) error {
				if tx.Migrator().HasColumn(&ChannelBillingProfile{}, "balance_fetch_mode") &&
					!tx.Migrator().HasColumn(&ChannelBillingProfile{}, "billing_source") {
					if err := tx.Migrator().RenameColumn(&ChannelBillingProfile{}, "balance_fetch_mode", "billing_source"); err != nil {
						return err
					}
				}
				if tx.Migrator().HasColumn(&ChannelBillingProfile{}, "balance_fetch_config") &&
					!tx.Migrator().HasColumn(&ChannelBillingProfile{}, "billing_config") {
					if err := tx.Migrator().RenameColumn(&ChannelBillingProfile{}, "balance_fetch_config", "billing_config"); err != nil {
						return err
					}
				}
				return tx.AutoMigrate(&ChannelBillingProfile{})
			},
		},
		{
			Version:     "202605231230_provider_migration_owned_qwen_data",
			Description: "normalize provider migration sources and upsert current qwen provider data",
			Up: func(tx *gorm.DB) error {
				if err := normalizeProviderMigrationLegacySourcesWithDB(tx); err != nil {
					return err
				}
				if err := normalizeProviderPricingLegacySourcesWithDB(tx); err != nil {
					return err
				}
				if err := upsertProviderMigrationProvidersWithDB(tx, "qwen"); err != nil {
					return err
				}
				return nil
			},
		},
		{
			Version:     "202605231330_qwen_provider_response_and_image_endpoints",
			Description: "upsert qwen provider response and image endpoint support",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen")
			},
		},
		{
			Version:     "202605231430_qwen_provider_image_edit_endpoint",
			Description: "upsert qwen provider image edit endpoint support",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen")
			},
		},
		{
			Version:     "202605231500_qwen_image_provider_pricing",
			Description: "upsert qwen image provider per-image pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen")
			},
		},
		{
			Version:     "202605231620_provider_model_tags",
			Description: "add provider model tags and backfill from existing model classification",
			Up: func(tx *gorm.DB) error {
				return backfillProviderModelTagsWithDB(tx)
			},
		},
		{
			Version:     "202605251930_channel_protocol_ali_label",
			Description: "rename ali channel protocol label to Ali",
			Up: func(tx *gorm.DB) error {
				return tx.Model(&ChannelProtocolCatalog{}).
					Where("name = ?", "ali").
					Updates(map[string]any{
						"label":      "Ali",
						"updated_at": helper.GetTimestamp(),
					}).Error
			},
		},
		{
			Version:     "202605261030_channel_billing_entitlement_framework",
			Description: "upgrade channel billing items to standard entitlement fields and add alert events",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelBillingSnapshotItem{}, &ChannelBillingAlertEvent{})
			},
		},
		{
			Version:     "202605261230_refresh_deepseek_provider_catalog",
			Description: "upsert deepseek provider migration rows for v4 models and current aliases",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "deepseek")
			},
		},
		{
			Version:     "202605261700_deepseek_messages_endpoint_support",
			Description: "refresh deepseek provider migration rows to expose chat and messages endpoints",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "deepseek")
			},
		},
		{
			Version:     "202606091030_deepseek_reasoning_model_tags",
			Description: "mark deepseek reasoning-capable provider models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "deepseek")
			},
		},
		{
			Version:     "202605271030_channel_capability_disable_observability",
			Description: "add runtime disable metadata to channel model and endpoint capabilities",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModel{}, &ChannelModelEndpoint{})
			},
		},
		{
			Version:     "202605271130_channel_circuit_breaker_state",
			Description: "add persisted channel circuit breaker state for metric auto recovery",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelCircuitBreakerState{})
			},
		},
		{
			Version:     "202605291030_channel_circuit_breaker_events",
			Description: "add channel circuit breaker event history",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelCircuitBreakerEvent{})
			},
		},
		{
			Version:     "202605291100_redemption_issue_audit_logs",
			Description: "add redemption issue audit logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&RedemptionIssueAuditLog{})
			},
		},
		{
			Version:     "202606051130_anthropic_claude48_provider_catalog",
			Description: "upsert anthropic provider migration rows for claude opus 4.8 pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "anthropic")
			},
		},
		{
			Version:     "202606091030_add_qwen37_plus_provider_model",
			Description: "upsert qwen3.7-plus official provider model and tiered pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen")
			},
		},
		{
			Version:     "202606091130_group_channel_billing_ratio",
			Description: "add group channel billing ratio and backfill from group ratio",
			Up: func(tx *gorm.DB) error {
				return backfillGroupChannelBillingRatioWithDB(tx)
			},
		},
		{
			Version:     "202606101000_api_tokens_updated_time",
			Description: "add token updated_time and backfill existing rows from created_time",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&Token{}); err != nil {
					return err
				}
				return tx.Exec(
					"UPDATE api_tokens SET updated_time = COALESCE(NULLIF(created_time, 0), ?) WHERE COALESCE(updated_time, 0) = 0",
					helper.GetTimestamp(),
				).Error
			},
		},
		{
			Version:     "202606111030_refresh_zhipu_provider_models",
			Description: "upsert zhipu official provider models and pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "zhipu")
			},
		},
		{
			Version:     "202606111130_zhipu_messages_endpoint_support",
			Description: "upsert zhipu official messages endpoint support for claude-compatible models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "zhipu")
			},
		},
		{
			Version:     "202606111140_channel_protocol_zhipu_label",
			Description: "rename zhipu channel protocol label to ChatGLM",
			Up: func(tx *gorm.DB) error {
				return tx.Model(&ChannelProtocolCatalog{}).
					Where("name = ?", "zhipu").
					Updates(map[string]any{
						"label":      "ChatGLM",
						"updated_at": helper.GetTimestamp(),
					}).Error
			},
		},
		{
			Version:     "202606111150_zhipu_channel_endpoint_baseline_cleanup",
			Description: "rebuild zhipu channel endpoints from official provider endpoint baseline",
			Up: func(tx *gorm.DB) error {
				return cleanupChannelEndpointBaselineWithDB(tx, "zhipu", "zhipu", true)
			},
		},
		{
			Version:     "202606111160_qwen_channel_endpoint_baseline_cleanup",
			Description: "rebuild qwen channel endpoints from official provider endpoint baseline",
			Up: func(tx *gorm.DB) error {
				if err := upsertProviderMigrationProvidersWithDB(tx, "qwen"); err != nil {
					return err
				}
				return cleanupChannelEndpointBaselineWithDB(tx, "ali", "qwen", false)
			},
		},
		{
			Version:     "202606111210_refresh_volcengine_provider_models",
			Description: "refresh volcengine official provider models and channel endpoint baseline",
			Up: func(tx *gorm.DB) error {
				if err := upsertProviderMigrationProvidersWithDB(tx, "volcengine"); err != nil {
					return err
				}
				if err := renameVolcengineOldModelNamesWithDB(tx); err != nil {
					return err
				}
				return cleanupChannelEndpointBaselineWithDB(tx, "doubao", "volcengine", false)
			},
		},
		{
			Version:     "202606111230_channel_protocol_volcengine_label",
			Description: "rename doubao channel protocol label to Volcengine",
			Up: func(tx *gorm.DB) error {
				return tx.Model(&ChannelProtocolCatalog{}).
					Where("name = ?", "doubao").
					Updates(map[string]any{
						"label":       "Volcengine",
						"description": "Volcengine Ark",
						"updated_at":  helper.GetTimestamp(),
					}).Error
			},
		},
		{
			Version:     "202606151030_add_zhipu_glm52_provider_model",
			Description: "upsert zhipu official glm-5.2 provider model",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "zhipu")
			},
		},
		{
			Version:     "202606171030_procurement_cost_tables",
			Description: "add procurement cost batch and request consumption tables",
			Up: func(tx *gorm.DB) error {
				return ensureProcurementCostTablesWithDB(tx)
			},
		},
		{
			Version:     "202606181030_channel_billing_purchase_fields",
			Description: "add purchase fields to channel billing snapshots",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelBillingSnapshot{})
			},
		},
		{
			Version:     "202606191030_refresh_zhipu_glm52_pricing",
			Description: "refresh zhipu provider migration data for glm-5.2 pricing and official metadata",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "zhipu")
			},
		},
		{
			Version:     "202606191100_refresh_zhipu_glm_image_pricing",
			Description: "refresh zhipu provider migration data for glm-image pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "zhipu")
			},
		},
		{
			Version:     "202606191140_provider_model_specification",
			Description: "add provider model specification field and refresh zhipu official image usage spec",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ProviderModel{}); err != nil {
					return err
				}
				return upsertProviderMigrationProvidersWithDB(tx, "zhipu")
			},
		},
		{
			Version:     "202606261430_refresh_qwen_new_model_aliases",
			Description: "upsert qwen official qwen3 max snapshot and coder models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen")
			},
		},
		{
			Version:     "202606191230_refresh_provider_image_model_specifications",
			Description: "refresh official image model specifications for supported providers",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(
					tx,
					"openai",
					"google",
					"hunyuan",
					"minimax",
					"qwen",
					"stepfun",
					"volcengine",
					"zhipu",
				)
			},
		},
		{
			Version:     "202606211230_billing_currency_charge_rate",
			Description: "migrate billing currency yyc_per_unit values into charge_rate",
			Up: func(tx *gorm.DB) error {
				return migrateBillingCurrencyChargeRateWithDB(tx)
			},
		},
		{
			Version:     "202606221030_user_balance_lot_amount_columns",
			Description: "ensure user balance lot amount columns exist and backfill legacy yyc columns",
			Up: func(tx *gorm.DB) error {
				return ensureUserBalanceLotAmountColumnsWithDB(tx)
			},
		},
		{
			Version:     "202606271700_user_balance_lot_transaction_amount_columns",
			Description: "ensure user balance lot transaction amount columns exist and backfill legacy yyc columns",
			Up: func(tx *gorm.DB) error {
				return ensureUserBalanceLotTransactionAmountColumnsWithDB(tx)
			},
		},
		{
			Version:     "202606231030_openai_realtime_model_tags",
			Description: "refresh openai provider migration rows to mark realtime voice models with realtime capability tags",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202606231130_qwen_realtime_voice_models",
			Description: "upsert qwen official realtime voice and omni websocket models and refresh channel endpoint baseline",
			Up: func(tx *gorm.DB) error {
				if err := upsertProviderMigrationProvidersWithDB(tx, "qwen"); err != nil {
					return err
				}
				return cleanupChannelEndpointBaselineWithDB(tx, "ali", "qwen", false)
			},
		},
		{
			Version:     "202606231230_zhipu_realtime_voice_models",
			Description: "upsert zhipu official realtime voice models and refresh channel endpoint baseline",
			Up: func(tx *gorm.DB) error {
				if err := upsertProviderMigrationProvidersWithDB(tx, "zhipu"); err != nil {
					return err
				}
				return cleanupChannelEndpointBaselineWithDB(tx, "zhipu", "zhipu", true)
			},
		},
		{
			Version:     "202606241850_procurement_cost_table_schema_repair",
			Description: "ensure procurement cost unit columns exist for previously migrated databases",
			Up: func(tx *gorm.DB) error {
				return ensureProcurementCostTablesWithDB(tx)
			},
		},
		{
			Version:     "202607131000_channel_procurement_constraint_windows",
			Description: "add purchase validity and procurement entitlement window state",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelBillingSnapshot{}); err != nil {
					return err
				}
				return ensureProcurementCostTablesWithDB(tx)
			},
		},
		{
			Version:     "202606271030_user_wallet_address_case_insensitive_unique",
			Description: "normalize wallet addresses, clean duplicate bindings, and add case-insensitive unique index",
			Up: func(tx *gorm.DB) error {
				return ensureUserWalletAddressCaseInsensitiveUniqueWithDB(tx)
			},
		},
		{
			Version:     "202606271430_service_package_scope_usage_counters",
			Description: "extend service packages with request quota, period, concurrency, and usage counters",
			Up: func(tx *gorm.DB) error {
				return migrateServicePackageScopeAndUsageCountersWithDB(tx)
			},
		},
		{
			Version:     "202606281030_rename_doubao_protocol_to_volcengine",
			Description: "rename historical doubao protocol key to volcengine while keeping runtime alias compatibility",
			Up: func(tx *gorm.DB) error {
				return renameDoubaoProtocolToVolcengineWithDB(tx)
			},
		},
		{
			Version:     "202606281130_entitlement_concurrency_counters",
			Description: "add shared entitlement concurrency counters and topup concurrency fields",
			Up: func(tx *gorm.DB) error {
				return migrateEntitlementConcurrencyWithDB(tx)
			},
		},
		{
			Version:     "202606281230_rename_volcengine_provider_display_name",
			Description: "rename volcengine provider display name from Volcengine Ark to Volcengine",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "volcengine")
			},
		},
		{
			Version:     "202606281330_refresh_provider_display_names",
			Description: "refresh qwen, hunyuan, baidu, and zhipu provider display names",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen", "hunyuan", "baidu", "zhipu")
			},
		},
		{
			Version:     "202606281430_hide_volcengine_realtime_protocol_catalog_item",
			Description: "hide legacy volcengine realtime protocol catalog item from admin protocol selector",
			Up: func(tx *gorm.DB) error {
				return tx.Model(&ChannelProtocolCatalog{}).
					Where("name = ?", "volcengine-realtime").
					Updates(map[string]any{
						"enabled":    false,
						"updated_at": helper.GetTimestamp(),
					}).Error
			},
		},
		{
			Version:     "202606281530_rename_volcengine_realtime_channels_to_volcengine",
			Description: "rename historical volcengine realtime channel rows to canonical volcengine protocol",
			Up: func(tx *gorm.DB) error {
				return renameVolcengineRealtimeChannelsToVolcengineWithDB(tx)
			},
		},
		{
			Version:     "202606301030_remove_default_user_group_and_legacy_balance_sources",
			Description: "remove deprecated default user group option and migrate legacy balance lot sources to topup orders",
			Up: func(tx *gorm.DB) error {
				return removeDefaultUserGroupAndLegacyBalanceSourcesWithDB(tx)
			},
		},
		{
			Version:     "202606301130_cancel_pending_package_subscriptions",
			Description: "cancel historical pending package subscriptions after removing scheduled package activation",
			Up: func(tx *gorm.DB) error {
				return cancelHistoricalPendingPackageSubscriptionsWithDB(tx)
			},
		},
		{
			Version:     "202607011030_rebuild_group_model_routes_for_published_channel_models",
			Description: "rebuild group model routes from published channel models only",
			Up: func(tx *gorm.DB) error {
				return rebuildGroupModelChannelsForPublishedChannelModelsWithDB(tx)
			},
		},
		{
			Version:     "202607011130_refresh_qwen_vision_model_specifications",
			Description: "refresh qwen official vision model tags and input specifications",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen")
			},
		},
		{
			Version:     "202607021030_refresh_provider_vision_model_specifications",
			Description: "refresh official vision model tags and input specifications for supported providers",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai", "anthropic", "zhipu", "volcengine")
			},
		},
		{
			Version:     "202607021130_channel_model_explicit_publish",
			Description: "add explicit channel model publish fields and backfill currently routable models",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelModel{}); err != nil {
					return err
				}
				if err := backfillExplicitPublishedChannelModelsWithDB(tx); err != nil {
					return err
				}
				return rebuildGroupModelChannelsForPublishedChannelModelsWithDB(tx)
			},
		},
		{
			Version:     "202607031030_channel_endpoint_policy_templates",
			Description: "allow multiple endpoint policies by template and backfill endpoint base URLs as access policies",
			Up: func(tx *gorm.DB) error {
				return migrateChannelEndpointPolicyTemplatesWithDB(tx)
			},
		},
		{
			Version:     "202607041000_drop_automatic_channel_toggle_options",
			Description: "remove deprecated automatic channel toggle options from system settings",
			Up: func(tx *gorm.DB) error {
				return removeAutomaticChannelToggleOptionsWithDB(tx)
			},
		},
		{
			Version:     "202607061100_provider_text_cache_pricing_components",
			Description: "upsert official text cache read and write pricing components for supported providers",
			Up: func(tx *gorm.DB) error {
				return upsertProviderTextCachePricingComponentsWithDB(tx)
			},
		},
		{
			Version:     "202607071030_api_token_request_count_limits",
			Description: "add request count limit fields to API tokens",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&Token{}); err != nil {
					return err
				}
				return tx.Exec(`
					UPDATE api_tokens
					SET unlimited_request_count = TRUE
					WHERE COALESCE(remain_request_count, 0) = 0
					  AND COALESCE(used_request_count, 0) = 0
					`).Error
			},
		},
		{
			Version:     "202607071130_balance_credit_origins",
			Description: "classify balance credit origins and reconcile legacy user quota into gift balance lots",
			Up: func(tx *gorm.DB) error {
				return migrateBalanceCreditOriginsWithDB(tx)
			},
		},
		{
			Version:     "202607071145_drop_users_quota",
			Description: "drop legacy users quota balance mirror after reconciling into balance lots",
			Up: func(tx *gorm.DB) error {
				return dropLegacyUsersQuotaWithDB(tx)
			},
		},
		{
			Version:     "202607081030_channel_model_published_names",
			Description: "split channel model identity from public published model names",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelModel{}); err != nil {
					return err
				}
				now := helper.GetTimestamp()
				if err := tx.Model(&ChannelModel{}).
					Where("publish_enabled = ? AND COALESCE(NULLIF(TRIM(published_model), ''), '') = ''", true).
					Updates(map[string]any{
						"published_model": gorm.Expr("model"),
						"updated_at":      now,
					}).Error; err != nil {
					return err
				}
				return rebuildGroupModelChannelsForPublishedChannelModelsWithDB(tx)
			},
		},
		{
			Version:     "202607091030_reasoning_only_provider_model_tags",
			Description: "refresh provider model tags for reasoning-only text protocol models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai", "deepseek", "xai")
			},
		},
		{
			Version:     "202607101030_repair_provider_text_cache_pricing_components",
			Description: "restore provider text cache pricing components removed by provider catalog refreshes",
			Up: func(tx *gorm.DB) error {
				return upsertProviderTextCachePricingComponentsWithDB(tx)
			},
		},
		{
			Version:     "202607101130_refresh_openai_provider_for_gpt56_models",
			Description: "refresh openai provider migration rows to add GPT-5.6 family models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202607101230_refresh_official_deprecated_provider_models",
			Description: "mark officially deprecated openai, anthropic, and deepseek provider models",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai", "anthropic", "deepseek")
			},
		},
		{
			Version:     "202607111030_drop_channel_model_inactive",
			Description: "drop legacy inactive column from channel models",
			Up: func(tx *gorm.DB) error {
				return dropChannelModelInactiveWithDB(tx)
			},
		},
		{
			Version:     "202607111130_backfill_reconciliation_balance_order_groups",
			Description: "backfill group ownership for legacy balance reconciliation topup orders",
			Up: func(tx *gorm.DB) error {
				return backfillReconciliationBalanceOrderGroupsWithDB(tx)
			},
		},
		{
			Version:     "202607111430_log_billing_source_details",
			Description: "add concrete billing source fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202607151030_channel_test_signal_source",
			Description: "track whether channel model health signals come from manual or automatic checks",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelTest{})
			},
		},
		{
			Version:     "202607181930_entitlement_products",
			Description: "add unified entitlement product catalog and backfill topup plans and service packages",
			Up: func(tx *gorm.DB) error {
				return syncEntitlementProductsFromLegacyWithDB(tx)
			},
		},
		{
			Version:     "202607181945_drop_entitlement_product_legacy_source",
			Description: "use entitlement product IDs as source IDs and drop legacy source columns",
			Up: func(tx *gorm.DB) error {
				return cleanupEntitlementProductLegacySourceColumnsWithDB(tx)
			},
		},
		{
			Version:     "202607182030_topup_plan_visibility_scope",
			Description: "align topup plan visibility with entitlement products and service packages",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&TopupPlan{}, &TopupPlanVisibleUser{}); err != nil {
					return err
				}
				if err := tx.Exec(`
					UPDATE topup_plans
					SET visibility_scope = CASE
						WHEN public_visible = TRUE THEN ?
						ELSE ?
					END
					WHERE COALESCE(TRIM(visibility_scope), '') = ''
				`, ServicePackageVisibilityScopeAll, ServicePackageVisibilityScopeUser).Error; err != nil {
					return err
				}
				return syncEntitlementProductsFromLegacyWithDB(tx)
			},
		},
		{
			Version:     "202607191630_channel_billing_source",
			Description: "rename channel billing profile billing mode to billing source",
			Up: func(tx *gorm.DB) error {
				if tx.Migrator().HasColumn(&ChannelBillingProfile{}, "billing_mode") &&
					!tx.Migrator().HasColumn(&ChannelBillingProfile{}, "billing_source") {
					if err := tx.Migrator().RenameColumn(&ChannelBillingProfile{}, "billing_mode", "billing_source"); err != nil {
						return err
					}
				}
				return tx.AutoMigrate(&ChannelBillingProfile{})
			},
		},
		{
			Version:     "202607191700_redemption_entitlement_snapshots",
			Description: "add entitlement binding and snapshot fields to redemption codes and issue audits",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&Redemption{}, &RedemptionIssueAuditLog{}); err != nil {
					return err
				}
				return nil
			},
		},
		{
			Version:     "202607191710_repair_redemption_entitlement_columns",
			Description: "repair missing redemption entitlement binding and snapshot columns",
			Up: func(tx *gorm.DB) error {
				statements := []string{
					`ALTER TABLE redemptions ADD COLUMN IF NOT EXISTS entitlement_product_id varchar(36) NOT NULL DEFAULT ''`,
					`ALTER TABLE redemptions ADD COLUMN IF NOT EXISTS product_kind varchar(32) NOT NULL DEFAULT ''`,
					`ALTER TABLE redemptions ADD COLUMN IF NOT EXISTS product_name_snapshot varchar(64) NOT NULL DEFAULT ''`,
					`ALTER TABLE redemptions ADD COLUMN IF NOT EXISTS quota_amount_snapshot numeric(30,6) NOT NULL DEFAULT 0`,
					`ALTER TABLE redemptions ADD COLUMN IF NOT EXISTS quota_currency_snapshot varchar(16) NOT NULL DEFAULT 'YYC'`,
					`ALTER TABLE redemptions ADD COLUMN IF NOT EXISTS validity_days_snapshot integer NOT NULL DEFAULT 0`,
					`ALTER TABLE redemptions ADD COLUMN IF NOT EXISTS group_id_snapshot varchar(36) NOT NULL DEFAULT ''`,
					`ALTER TABLE redemption_issue_audit_logs ADD COLUMN IF NOT EXISTS entitlement_product_id char(36) NOT NULL DEFAULT ''`,
					`ALTER TABLE redemption_issue_audit_logs ADD COLUMN IF NOT EXISTS product_name_snapshot varchar(64) NOT NULL DEFAULT ''`,
					`ALTER TABLE redemption_issue_audit_logs ADD COLUMN IF NOT EXISTS quota_amount_snapshot numeric(30,6) NOT NULL DEFAULT 0`,
					`ALTER TABLE redemption_issue_audit_logs ADD COLUMN IF NOT EXISTS quota_currency_snapshot varchar(16) NOT NULL DEFAULT 'YYC'`,
					`ALTER TABLE redemption_issue_audit_logs ADD COLUMN IF NOT EXISTS validity_days_snapshot integer NOT NULL DEFAULT 0`,
				}
				for _, statement := range statements {
					if err := tx.Exec(statement).Error; err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202607191720_cleanup_legacy_redemptions",
			Description: "remove legacy codes without entitlement bindings",
			Up: func(tx *gorm.DB) error {
				if err := tx.Exec(`
					DELETE FROM redemptions
					WHERE COALESCE(TRIM(entitlement_product_id), '') = ''
				`).Error; err != nil {
					return err
				}
				return nil
			},
		},
		{
			Version:     "202607211030_remove_group_base_ratio_and_official_markup",
			Description: "remove group base billing ratio and official price markup setting",
			Up: func(tx *gorm.DB) error {
				return removeGroupBaseRatioAndOfficialMarkupWithDB(tx)
			},
		},
		{
			Version:     "202607211130_model_channel_billing_ratio",
			Description: "add route-level billing ratio and replace ambiguous group ratio log field",
			Up: func(tx *gorm.DB) error {
				return migrateModelChannelBillingRatioWithDB(tx)
			},
		},
		{
			Version:     "202607221030_qwen_china_realtime_pricing_and_file_tag",
			Description: "fill China mainland Qwen realtime prices and mark existing file-transfer models",
			Up: func(tx *gorm.DB) error {
				return refreshQwenChinaPricingWithDB(tx)
			},
		},
		{
			Version:     "202607221130_qwen_china_catalog_extension",
			Description: "extend China mainland Qwen catalog with VL, audio, image, embedding, and rerank models",
			Up: func(tx *gorm.DB) error {
				return refreshQwenChinaPricingWithDB(tx)
			},
		},
		{
			Version:     "202607221230_qwen_file_input_specifications",
			Description: "add structured file input specifications for Qwen file transcription",
			Up: func(tx *gorm.DB) error {
				return refreshQwenChinaPricingWithDB(tx)
			},
		},
		{
			Version:     "202607221330_provider_file_input_capabilities",
			Description: "add documented file input capabilities for OpenAI, Anthropic, and Google catalog models",
			Up: func(tx *gorm.DB) error {
				return refreshOfficialProviderFileInputWithDB(tx)
			},
		},
		{
			Version:     "202607231100_remove_legacy_redemption_face_value",
			Description: "remove unbound legacy redemption records and obsolete face value columns",
			Up: func(tx *gorm.DB) error {
				if err := tx.Where("COALESCE(TRIM(entitlement_product_id), '') = ''").Delete(&Redemption{}).Error; err != nil {
					return err
				}
				if err := tx.Where("COALESCE(TRIM(entitlement_product_id), '') = ''").Delete(&RedemptionIssueAuditLog{}).Error; err != nil {
					return err
				}
				if err := tx.Exec(`ALTER TABLE redemptions ALTER COLUMN quota_amount_snapshot TYPE numeric(30,6)`).Error; err != nil {
					return err
				}
				if err := tx.Exec(`ALTER TABLE redemption_issue_audit_logs ALTER COLUMN quota_amount_snapshot TYPE numeric(30,6)`).Error; err != nil {
					return err
				}
				for _, column := range []string{
					"face_value_amount",
					"face_value_unit",
					"quota",
					"credit_validity_days",
				} {
					if tx.Migrator().HasColumn("redemptions", column) {
						if err := tx.Migrator().DropColumn("redemptions", column); err != nil {
							return err
						}
					}
				}
				return nil
			},
		},
		{
			Version:     "202607311000_user_package_subscription_created_at",
			Description: "add and backfill package subscription creation time",
			Up: func(tx *gorm.DB) error {
				return migrateUserPackageSubscriptionCreatedAtWithDB(tx)
			},
		},
		{
			Version:     "202608012210_user_balance_lot_entitlement_source_index",
			Description: "add index for active user balance entitlement source lookup",
			Up: func(tx *gorm.DB) error {
				return ensureUserBalanceLotEntitlementSourceIndexWithDB(tx)
			},
		},
		{
			Version:     "202608031430_log_route_decision",
			Description: "add structured initial and final route decision to request logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202608041000_log_billing_decision",
			Description: "add structured billing decision to request logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202608051000_log_procurement_retry_metadata",
			Description: "add procurement retry operator metadata to request logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202608061000_refresh_official_provider_catalog",
			Description: "refresh all official provider models, statuses, and pricing from the reviewed catalog snapshot",
			Up: func(tx *gorm.DB) error {
				return replaceProviderMigrationSeedsWithDB(tx)
			},
		},
		{
			Version:     "202608091030_identity_email",
			Description: "drop legacy passport identity bindings and add identity login sessions",
			Up: func(tx *gorm.DB) error {
				_ = tx.Migrator().DropTable("passport_identity_bindings")
				return tx.AutoMigrate(&IdentityLoginSession{})
			},
		},
		{
			Version:     "202608091130_user_notification_events",
			Description: "add idempotent user email notification outbox",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&UserNotificationEvent{}, &UserBalanceNotificationState{})
			},
		},
		{
			Version:     "202608200900_drop_wallet_identity_bindings",
			Description: "drop obsolete wallet identity bindings table after moving identity login into web3-bs",
			Up: func(tx *gorm.DB) error {
				return tx.Migrator().DropTable("wallet_identity_bindings")
			},
		},
		{
			Version:     "202608201100_identity_login_sessions",
			Description: "add local wallet identity login sessions",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&IdentityLoginSession{})
			},
		},
		{
			Version:     "202608231700_user_wallet_identity_did",
			Description: "add wallet identity DID to users",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&User{})
			},
		},
		{
			Version:     "202608261030_user_identity_avatar_url",
			Description: "add wallet identity avatar URL to users",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&User{})
			},
		},
		{
			Version:     "202609161730_channel_billing_snapshot_upgrade_fields",
			Description: "add channel billing snapshot plan upgrade fields",
			Up: func(tx *gorm.DB) error {
				return ensureChannelBillingSnapshotPurchaseFieldsWithDB(tx)
			},
		},
		{
			Version:     "202609201000_user_low_balance_preferences",
			Description: "add per-user low balance threshold and notify switch to users",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&User{})
			},
		},
		{
			Version:     "202609201100_refresh_official_provider_catalog",
			Description: "refresh official provider models and verified pricing from the September catalog review",
			Up: func(tx *gorm.DB) error {
				return replaceProviderMigrationSeedsWithDB(tx)
			},
		},
		{
			Version:     "202609201200_expand_official_provider_catalog",
			Description: "add reviewed mainstream model providers from the OpenRouter provider landscape",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(
					tx,
					"moonshot",
					"amazon-nova",
					"meta",
					"black-forest-labs",
					"perplexity",
					"voyageai",
					"deepgram",
					"assemblyai",
				)
			},
		},
		{
			Version:     "202609281200_refresh_official_provider_catalog",
			Description: "refresh official model additions, retired aliases, and verified pricing from the September 28 catalog review",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai", "anthropic", "deepseek", "qwen")
			},
		},
		{
			Version:     "202609281000_api_token_sort_indexes",
			Description: "add created_time and updated_time indexes on api_tokens for token list ordering",
			Up: func(tx *gorm.DB) error {
				return ensureTokenSortIndexesWithDB(tx)
			},
		},
		{
			Version:     "202609281100_channel_list_indexes",
			Description: "add status and created_time indexes on channels for channel list filter and ordering",
			Up: func(tx *gorm.DB) error {
				return ensureChannelListIndexesWithDB(tx)
			},
		},
		{
			Version:     "202609291200_channel_cost_tracking_mode",
			Description: "add cost_tracking_mode to channel billing profiles and backfill from existing procurement batches",
			Up: func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&ChannelBillingProfile{}); err != nil {
					return err
				}
				if tx.Dialector.Name() == "postgres" {
					if err := tx.Exec(`ALTER TABLE ` + ChannelBillingProfilesTableName +
						` ADD COLUMN IF NOT EXISTS cost_tracking_mode varchar(64) NOT NULL DEFAULT 'untracked'`).Error; err != nil {
						return err
					}
				}
				return backfillChannelCostTrackingModeWithDB(tx)
			},
		},
		{
			Version:     "202610061200_image_edit_mask_capabilities",
			Description: "declare mask support on /v1/images/edits for inpainting-capable image models and catalog wanx2.1-imageedit",
			Up: func(tx *gorm.DB) error {
				return refreshProviderImageEditMaskCapabilityWithDB(tx)
			},
		},
		{
			Version:     "202610071200_qwen_pricing_source_url",
			Description: "backfill auditable source URLs on Qwen pricing rows by currency and correct qwen3.8-max international price",
			Up: func(tx *gorm.DB) error {
				return refreshQwenPricingSourceURLWithDB(tx)
			},
		},
		{
			Version:     "202610081200_qwen_pricing_cny_unify",
			Description: "unify Qwen pricing to CNY with a provider-level pricing_url, clear per-model source URLs to inherit it, and catalog qwen-image-3.0",
			Up: func(tx *gorm.DB) error {
				return unifyQwenPricingToCNYWithDB(tx)
			},
		},
		{
			Version:     "202610091200_openai_gpt61sol_provider_catalog",
			Description: "upsert openai provider migration rows for gpt-6.1-sol pricing (official: $2/1M input, $10/1M output)",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
		{
			Version:     "202610091230_openai_gpt61sol_text_cache_pricing",
			Description: "upsert gpt-6.1-sol text cache pricing components (official: $0.10/1M cached input, $2.50/1M cache writes)",
			Up: func(tx *gorm.DB) error {
				return upsertProviderTextCachePricingComponentsWithDB(tx)
			},
		},
		{
			Version:     "202610101200_drop_channel_billing_profile_enabled",
			Description: "drop the always-true, unused enabled column from channel_billing_profiles",
			Up: func(tx *gorm.DB) error {
				if tx.Migrator().HasColumn(&ChannelBillingProfile{}, "enabled") {
					if err := tx.Migrator().DropColumn(&ChannelBillingProfile{}, "enabled"); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version:     "202610111200_channel_model_target_margin",
			Description: "add per-channel-model target_margin override column for the pricing closed loop",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModel{})
			},
		},
		{
			Version:     "202610111300_channel_model_cost_rates",
			Description: "create channel_model_cost_rates for the billing-service cost quote cache (P5 §A.4 step 2)",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelModelCostRate{})
			},
		},
		{
			Version:     "202610131200_refresh_official_provider_catalog",
			Description: "refresh official provider additions and lifecycle statuses verified against OpenAI and Anthropic catalogs on 2026-10-13",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai", "anthropic")
			},
		},
		{
			Version:     "202610161300_account_all_channel_costs",
			Description: "make every channel participate in cost accounting and migrate legacy untracked profiles to pending actual cost",
			Up: func(tx *gorm.DB) error {
				if !tx.Migrator().HasTable(&ChannelBillingProfile{}) {
					return nil
				}
				if err := tx.Model(&ChannelBillingProfile{}).
					Where("cost_tracking_mode = ? OR cost_tracking_mode = ? OR cost_tracking_mode IS NULL", ChannelCostTrackingModeUntracked, "").
					Update("cost_tracking_mode", ChannelCostTrackingModeActual).Error; err != nil {
					return err
				}
				if tx.Dialector.Name() == "postgres" {
					return tx.Exec(`ALTER TABLE ` + ChannelBillingProfilesTableName +
						` ALTER COLUMN cost_tracking_mode SET DEFAULT 'actual'`).Error
				}
				return nil
			},
		},
		{
			Version:     "202610171200_duty_incident_states",
			Description: "persist duty incident ownership and lifecycle state for the operator workbench",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&DutyIncidentState{})
			},
		},
		{
			Version:     "202610231200_restore_completed_channel_model_test_operations",
			Description: "treat persisted negative channel model test conclusions as completed operations",
			Up: func(tx *gorm.DB) error {
				return restoreCompletedChannelModelTestOperationsWithDB(tx)
			},
		},
		{
			Version:     "202610251200_refresh_official_provider_catalog",
			Description: "refresh verified OpenAI, Anthropic, xAI, and Moonshot model additions and lifecycle statuses",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai", "anthropic", "xai", "moonshot")
			},
		},
		{
			Version:     "202610261200_correct_minimax_m3_zhipu_glm53_catalog",
			Description: "catalog MiniMax M3 text models and correct official GLM-5.3 family pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "minimax", "zhipu")
			},
		},
		{
			Version:     "202610291200_refresh_official_provider_catalog",
			Description: "refresh official Qwen, MiniMax, xAI, and Deepgram models, prices, and lifecycle states",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "qwen", "minimax", "xai", "deepgram")
			},
		},
		{
			Version:     "202611211200_refresh_official_provider_catalog",
			Description: "refresh official OpenAI, Anthropic, Qwen, DeepSeek, MiniMax, xAI, and Deepgram catalog additions, retirements, and pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai", "anthropic", "qwen", "deepseek", "minimax", "xai", "deepgram")
			},
		},
		{
			Version:     "202611281200_channel_alert_states",
			Description: "persist channel alert acknowledgement and resolution state",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&ChannelAlertState{})
			},
		},
		{
			Version:     "202611281500_token_auto_failover",
			Description: "default token channel failover to enabled",
			Up: func(tx *gorm.DB) error {
				if tx.Migrator().HasColumn(&Token{}, "AutoFailover") {
					return nil
				}
				return tx.Migrator().AddColumn(&Token{}, "AutoFailover")
			},
		},
		{
			Version:     "202612031200_refresh_google_gemini_catalog",
			Description: "refresh official Gemini models, lifecycle states, and standard pricing",
			Up:          refreshGoogleGeminiCatalogWithDB,
		},
		{
			Version:     "202612081200_refresh_deepseek_catalog",
			Description: "refresh official DeepSeek models, lifecycle states, and peak pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "deepseek")
			},
		},
		{
			Version:     "202612081230_correct_deepseek_flash_channel_type",
			Description: "correct DeepSeek Flash channel model type and default endpoint",
			Up:          correctDeepSeekFlashChannelTypeWithDB,
		},
		{
			Version:     "202612091200_personal_default_groups",
			Description: "enable private default groups for existing active personal channel owners",
			Up:          migratePersonalDefaultGroups,
		},
		{
			Version:     "202612111200_worker_ownership",
			Description: "persist task ownership, cancellation and periodic job intervals",
			Up:          func(tx *gorm.DB) error { return tx.AutoMigrate(&AsyncTask{}, &PeriodicJob{}) },
		},
		{
			Version:     "202612121200_refresh_openai_gpt63_astra_catalog",
			Description: "upsert the official OpenAI GPT-6.3 Astra model and pricing",
			Up: func(tx *gorm.DB) error {
				return upsertProviderMigrationProvidersWithDB(tx, "openai")
			},
		},
	}
}

func runMainVersionedMigrations(db *gorm.DB) error {
	return runVersionedMigrations(db, migrationScopeMain, mainVersionedMigrations())
}

func ensureMainVersionedMigrationsCurrent(db *gorm.DB) error {
	return ensureVersionedMigrationsCurrent(db, migrationScopeMain, mainVersionedMigrations())
}

func correctDeepSeekFlashChannelTypeWithDB(tx *gorm.DB) error {
	deepSeekChannels := tx.Session(&gorm.Session{NewDB: true}).
		Model(&PlatformChannel{}).Select("id").Where("protocol = ?", "deepseek")
	return tx.Model(&ChannelModel{}).
		Where("channel_id IN (?) AND type = ?", deepSeekChannels, ProviderModelTypeImage).
		Where("(upstream_model = ? OR (upstream_model = '' AND model = ?))", "deepseek-flash", "deepseek-flash").
		Updates(map[string]any{
			"type": ProviderModelTypeText,
			"endpoint": gorm.Expr("CASE WHEN endpoint IN ? THEN endpoint ELSE ? END",
				[]string{ChannelModelEndpointChat, ChannelModelEndpointMessages, ChannelModelEndpointResponses},
				ChannelModelEndpointResponses),
		}).Error
}

// migrateRedemptionGroupFaceValueWithDB upgrades the legacy redemption columns
// when they exist. The current baseline model stores these values in
// quota_amount_snapshot/quota_currency_snapshot and intentionally no longer
// declares face_value_amount, face_value_unit, or quota. A fresh database runs
// the baseline before historical migrations, so unconditionally altering the
// removed columns makes a clean install fail.
func migrateRedemptionGroupFaceValueWithDB(tx *gorm.DB) error {
	if tx == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := tx.AutoMigrate(&Redemption{}); err != nil {
		return err
	}
	hasAmount := tx.Migrator().HasColumn("redemptions", "face_value_amount")
	hasUnit := tx.Migrator().HasColumn("redemptions", "face_value_unit")
	hasQuota := tx.Migrator().HasColumn("redemptions", "quota")

	if hasAmount && tx.Dialector.Name() == "postgres" {
		if err := tx.Exec(
			`ALTER TABLE redemptions
			 ALTER COLUMN face_value_amount TYPE numeric(30,8)
			 USING face_value_amount::numeric`,
		).Error; err != nil {
			return err
		}
	}
	if hasUnit {
		if err := tx.Exec(
			"UPDATE redemptions SET face_value_unit = ? WHERE COALESCE(face_value_unit, '') = ''",
			"YYC",
		).Error; err != nil {
			return err
		}
	}
	if hasAmount && hasQuota {
		return tx.Exec(
			`UPDATE redemptions
			 SET face_value_amount = LEAST(
			   quota::numeric,
			   9999999999999999999999.99999999::numeric
			 )
			 WHERE COALESCE(face_value_amount, 0) = 0
			   AND COALESCE(quota, 0) > 0`,
		).Error
	}
	return nil
}

func migrateUserPackageSubscriptionCreatedAtWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&UserPackageSubscription{}); err != nil {
		return err
	}
	return db.Exec(`
		UPDATE user_package_subscriptions
		SET created_at = CASE
			WHEN updated_at > 0 AND started_at > 0 AND updated_at < started_at THEN updated_at
			WHEN started_at > 0 THEN started_at
			WHEN updated_at > 0 THEN updated_at
			ELSE started_at
		END
		WHERE created_at <= 0
	`).Error
}

func migrateModelChannelBillingRatioWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&GroupModelChannel{}, &Log{}); err != nil {
		return err
	}
	if db.Migrator().HasColumn(EventLogsTableName, "billing_group_ratio") {
		if err := db.Migrator().DropColumn(EventLogsTableName, "billing_group_ratio"); err != nil {
			return err
		}
	}
	return nil
}

func removeGroupBaseRatioAndOfficialMarkupWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if db.Migrator().HasColumn((&GroupCatalog{}).TableName(), "billing_ratio") {
		if err := db.Migrator().DropColumn((&GroupCatalog{}).TableName(), "billing_ratio"); err != nil {
			return err
		}
	}
	return db.Where("key = ?", "BillingOfficialMarkup").Delete(&Option{}).Error
}

func removeAutomaticChannelToggleOptionsWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	return db.Exec(
		"DELETE FROM system_settings WHERE key IN ?",
		[]string{"AutomaticDisableChannelEnabled", "AutomaticEnableChannelEnabled"},
	).Error
}

func migrateChannelEndpointPolicyTemplatesWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&ChannelModelEndpointPolicy{}); err != nil {
		return err
	}
	if err := db.Model(&ChannelModelEndpointPolicy{}).
		Where("COALESCE(TRIM(template_key), '') = ''").
		Update("template_key", ChannelEndpointPolicyTemplateCustomRequestPolicy).Error; err != nil {
		return err
	}
	if err := db.Exec("DROP INDEX IF EXISTS uniq_channel_model_endpoint_policy").Error; err != nil {
		return err
	}
	if err := db.Exec(`
		CREATE UNIQUE INDEX IF NOT EXISTS uniq_channel_model_endpoint_policy
		ON channel_model_endpoint_policies (channel_id, model, endpoint, template_key)
	`).Error; err != nil {
		return err
	}
	endpointRows := make([]ChannelModelEndpoint, 0)
	if err := db.Where("COALESCE(TRIM(base_url), '') <> ''").Find(&endpointRows).Error; err != nil {
		return err
	}
	for _, row := range endpointRows {
		baseURL := normalizeConfiguredBaseURL(row.BaseURL)
		if baseURL == "" {
			continue
		}
		requestPolicy, err := json.Marshal(ChannelModelEndpointAccessPolicy{BaseURL: baseURL})
		if err != nil {
			return err
		}
		channelID := strings.TrimSpace(row.ChannelId)
		modelName := strings.TrimSpace(row.Model)
		endpoint := NormalizeRequestedChannelModelEndpoint(row.Endpoint)
		if channelID == "" || modelName == "" || endpoint == "" {
			continue
		}
		policyRow := ChannelModelEndpointPolicy{
			ID:            strings.ReplaceAll(random.GetUUID(), "-", ""),
			ChannelId:     channelID,
			Model:         modelName,
			Endpoint:      endpoint,
			Enabled:       true,
			TemplateKey:   ChannelEndpointPolicyTemplateOverrideEndpointBaseURL,
			RequestPolicy: string(requestPolicy),
			Reason:        "migrated from endpoint base_url",
			Source:        "migration",
			UpdatedAt:     helper.GetTimestamp(),
		}
		if err := db.Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "channel_id"},
				{Name: "model"},
				{Name: "endpoint"},
				{Name: "template_key"},
			},
			DoUpdates: clause.AssignmentColumns([]string{
				"enabled",
				"request_policy",
				"reason",
				"source",
				"updated_at",
			}),
		}).Create(&policyRow).Error; err != nil {
			return err
		}
	}
	if err := db.Model(&ChannelModelEndpoint{}).
		Where("COALESCE(TRIM(base_url), '') <> ''").
		Update("base_url", "").Error; err != nil {
		return err
	}
	return nil
}

func rebuildGroupModelChannelsForPublishedChannelModelsWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	channelIDs := make([]string, 0)
	if err := db.Model(&PlatformChannel{}).
		Select("id").
		Order("id asc").
		Pluck("id", &channelIDs).Error; err != nil {
		return err
	}
	for _, channelID := range normalizeTrimmedValuesPreserveOrder(channelIDs) {
		if err := refreshGroupModelChannelsForChannelWithDB(db, channelID, false); err != nil {
			return err
		}
	}
	return nil
}

func backfillExplicitPublishedChannelModelsWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	channelIDs := make([]string, 0)
	if err := db.Model(&PlatformChannel{}).
		Select("id").
		Order("id asc").
		Pluck("id", &channelIDs).Error; err != nil {
		return err
	}
	now := helper.GetTimestamp()
	for _, channelID := range normalizeTrimmedValuesPreserveOrder(channelIDs) {
		rows, err := listChannelModelRowsByChannelIDWithDB(db, channelID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.PublishEnabled || strings.TrimSpace(row.PublishStatus) != ChannelModelPublishStatusPendingPublish {
				continue
			}
			if err := db.Model(&ChannelModel{}).
				Where("channel_id = ? AND model = ?", strings.TrimSpace(row.ChannelId), strings.TrimSpace(row.Model)).
				Updates(map[string]any{
					"publish_enabled": true,
					"published_at":    now,
					"published_by":    "migration",
					"updated_at":      now,
				}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func cancelHistoricalPendingPackageSubscriptionsWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&UserPackageSubscription{}); err != nil {
		return err
	}
	return db.Model(&UserPackageSubscription{}).
		Where("status = ?", 5).
		Updates(map[string]any{
			"status":     UserPackageSubscriptionStatusCanceled,
			"updated_at": helper.GetTimestamp(),
		}).Error
}

func removeDefaultUserGroupAndLegacyBalanceSourcesWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&TopupOrder{}, &UserBalanceLot{}, &UserBalanceLotTransaction{}); err != nil {
		return err
	}
	if err := db.Where("key = ?", "DefaultUserGroup").Delete(&Option{}).Error; err != nil {
		return err
	}
	const legacyBalanceSource = "legacy_migration"
	lots := make([]UserBalanceLot, 0)
	if err := db.
		Where("source_type = ?", legacyBalanceSource).
		Order("created_at asc, id asc").
		Find(&lots).Error; err != nil {
		return err
	}
	if len(lots) == 0 {
		return nil
	}
	now := helper.GetTimestamp()
	for _, lot := range lots {
		normalizeUserBalanceLotRow(&lot)
		if strings.TrimSpace(lot.Id) == "" || strings.TrimSpace(lot.UserID) == "" {
			continue
		}
		transactionID := "legacy-balance-" + strings.TrimSpace(lot.Id)
		createdAt := lot.CreatedAt
		if createdAt <= 0 {
			createdAt = lot.GrantedAt
		}
		if createdAt <= 0 {
			createdAt = now
		}
		paidAt := lot.GrantedAt
		if paidAt <= 0 {
			paidAt = createdAt
		}
		groupID, err := resolveEnabledUserCurrentGroupIDWithDB(db, lot.UserID)
		if err != nil {
			return err
		}
		order := TopupOrder{
			Id:            random.GetUUID(),
			UserID:        strings.TrimSpace(lot.UserID),
			Status:        TopupOrderStatusFulfilled,
			Source:        TopupOrderSourceTopUpAPI,
			ProviderName:  "migration",
			TransactionID: transactionID,
			BusinessType:  TopupOrderBusinessBalance,
			OperationType: TopupOrderOperationTopup,
			CreditOrigin:  TopupOrderCreditOriginReconcile,
			Title:         "历史账户余额",
			Quota:         lot.TotalAmount,
			GroupID:       groupID,
			PaidAt:        paidAt,
			RedeemedAt:    paidAt,
			CreatedAt:     createdAt,
			UpdatedAt:     now,
		}
		if order.Quota <= 0 {
			order.Quota = lot.UsedAmount + lot.RemainingAmount
		}
		if order.Quota <= 0 {
			order.Quota = lot.RemainingAmount
		}
		normalizeTopupOrderRow(&order)
		existingOrder := TopupOrder{}
		if err := db.Where("transaction_id = ?", transactionID).Take(&existingOrder).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if err := db.Create(&order).Error; err != nil {
					return err
				}
			} else {
				return err
			}
		} else {
			order = existingOrder
			normalizeTopupOrderRow(&order)
		}
		if err := db.Model(&UserBalanceLot{}).
			Where("id = ? AND source_type = ?", lot.Id, legacyBalanceSource).
			Updates(map[string]any{
				"source_type": UserBalanceLotSourceTopup,
				"source_id":   order.Id,
				"updated_at":  now,
			}).Error; err != nil {
			return err
		}
		if err := db.Model(&UserBalanceLotTransaction{}).
			Where("lot_id = ? AND source_type = ?", lot.Id, legacyBalanceSource).
			Updates(map[string]any{
				"source_type": UserBalanceLotSourceTopup,
				"source_id":   order.Id,
				"updated_at":  now,
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

func migrateBalanceCreditOriginsWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&TopupOrder{}, &UserBalanceLot{}, &UserBalanceLotTransaction{}); err != nil {
		return err
	}
	if err := db.Exec(`
		UPDATE topup_orders
		SET credit_origin = ?
		WHERE business_type = ?
		  AND COALESCE(TRIM(credit_origin), '') = ''
	`, TopupOrderCreditOriginPaid, TopupOrderBusinessBalance).Error; err != nil {
		return err
	}
	if err := db.Exec(`
		UPDATE topup_orders
		SET credit_origin = ?
		WHERE business_type = ?
		  AND COALESCE(TRIM(credit_origin), '') NOT IN (?, ?, ?, ?, ?)
	`, TopupOrderCreditOriginPaid, TopupOrderBusinessBalance,
		TopupOrderCreditOriginPaid,
		TopupOrderCreditOriginAdmin,
		TopupOrderCreditOriginNewUser,
		TopupOrderCreditOriginInviter,
		TopupOrderCreditOriginReconcile,
	).Error; err != nil {
		return err
	}
	if err := db.Exec(`
		UPDATE topup_orders
		SET credit_origin = ?
		WHERE business_type = ?
		  AND source = ?
		  AND COALESCE(TRIM(provider_name), '') = 'admin'
		  AND COALESCE(TRIM(credit_origin), '') = ?
	`, TopupOrderCreditOriginAdmin, TopupOrderBusinessBalance, TopupOrderSourceTopUpAPI, TopupOrderCreditOriginPaid).Error; err != nil {
		return err
	}
	if err := db.Exec(`
		UPDATE topup_orders
		SET credit_origin = ?
		WHERE business_type = ?
		  AND source = ?
		  AND COALESCE(TRIM(provider_name), '') = 'migration'
		  AND COALESCE(TRIM(credit_origin), '') = ?
	`, TopupOrderCreditOriginReconcile, TopupOrderBusinessBalance, TopupOrderSourceTopUpAPI, TopupOrderCreditOriginPaid).Error; err != nil {
		return err
	}
	if err := reconcileLegacyUserQuotaToGiftLotsWithDB(db); err != nil {
		return err
	}
	return backfillReconciliationBalanceOrderGroupsWithDB(db)
}

func dropLegacyUsersQuotaWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if !db.Migrator().HasColumn("users", "quota") {
		return nil
	}
	return db.Migrator().DropColumn("users", "quota")
}

type legacyQuotaReconcileCandidate struct {
	UserID             string `gorm:"column:user_id"`
	Username           string `gorm:"column:username"`
	Quota              int64  `gorm:"column:quota"`
	ActiveLotRemaining int64  `gorm:"column:active_lot_remaining"`
	Delta              int64  `gorm:"column:delta"`
}

func reconcileLegacyUserQuotaToGiftLotsWithDB(db *gorm.DB) error {
	if !db.Migrator().HasColumn("users", "quota") {
		return nil
	}
	now := helper.GetTimestamp()
	candidates := make([]legacyQuotaReconcileCandidate, 0)
	if err := db.Raw(`
		SELECT
			u.id AS user_id,
			COALESCE(u.username, '') AS username,
			COALESCE(u.quota, 0) AS quota,
			COALESCE(SUM(CASE
				WHEN l.status = ?
				 AND l.remaining_amount > 0
				 AND (l.expires_at = 0 OR l.expires_at > ?)
				THEN l.remaining_amount
				ELSE 0
			END), 0) AS active_lot_remaining,
			COALESCE(u.quota, 0) - COALESCE(SUM(CASE
				WHEN l.status = ?
				 AND l.remaining_amount > 0
				 AND (l.expires_at = 0 OR l.expires_at > ?)
				THEN l.remaining_amount
				ELSE 0
			END), 0) AS delta
		FROM users u
		LEFT JOIN user_balance_lots l ON l.user_id = u.id
		WHERE COALESCE(u.quota, 0) > 0
		GROUP BY u.id, u.username, u.quota
		HAVING COALESCE(u.quota, 0) - COALESCE(SUM(CASE
				WHEN l.status = ?
				 AND l.remaining_amount > 0
				 AND (l.expires_at = 0 OR l.expires_at > ?)
				THEN l.remaining_amount
				ELSE 0
			END), 0) > 0
	`, UserBalanceLotStatusActive, now, UserBalanceLotStatusActive, now, UserBalanceLotStatusActive, now).Scan(&candidates).Error; err != nil {
		return err
	}
	for _, candidate := range candidates {
		userID := strings.TrimSpace(candidate.UserID)
		if userID == "" || candidate.Delta <= 0 {
			continue
		}
		transactionID := "balance-reconciliation-" + userID
		groupID, err := resolveEnabledUserCurrentGroupIDWithDB(db, userID)
		if err != nil {
			return err
		}
		order := TopupOrder{}
		if err := db.Where("transaction_id = ?", transactionID).Take(&order).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			order = TopupOrder{
				Id:            random.GetUUID(),
				UserID:        userID,
				Username:      strings.TrimSpace(candidate.Username),
				Status:        TopupOrderStatusFulfilled,
				Source:        TopupOrderSourceTopUpAPI,
				ProviderName:  "migration",
				TransactionID: transactionID,
				BusinessType:  TopupOrderBusinessBalance,
				OperationType: TopupOrderOperationTopup,
				CreditOrigin:  TopupOrderCreditOriginReconcile,
				Title:         "系统补录赠送余额",
				Amount:        0,
				Currency:      TopupOrderCurrencyCNY,
				Quota:         candidate.Delta,
				GroupID:       groupID,
				PaidAt:        now,
				RedeemedAt:    now,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			normalizeTopupOrderRow(&order)
			if err := db.Create(&order).Error; err != nil {
				return err
			}
		} else {
			normalizeTopupOrderRow(&order)
			if strings.TrimSpace(order.GroupID) == "" && groupID != "" {
				if err := db.Model(&TopupOrder{}).
					Where("id = ?", order.Id).
					Updates(map[string]any{
						"group_id":   groupID,
						"updated_at": now,
					}).Error; err != nil {
					return err
				}
				order.GroupID = groupID
			}
		}
		if _, _, err := CreditUserBalanceLotWithDB(db, UserBalanceLotCreditInput{
			UserID:      userID,
			SourceType:  UserBalanceLotSourceTopup,
			SourceID:    order.Id,
			TotalAmount: candidate.Delta,
			GrantedAt:   now,
			ExpiresAt:   0,
		}); err != nil {
			return err
		}
	}
	return nil
}

func resolveEnabledUserCurrentGroupIDWithDB(db *gorm.DB, userID string) (string, error) {
	normalizedUserID := strings.TrimSpace(userID)
	if normalizedUserID == "" {
		return "", nil
	}
	groupID, _, err := scanSingleGroupID(db.Raw(`
		SELECT u."group"
		FROM users u
		JOIN groups g ON g.id = u."group" AND g.enabled = TRUE
		WHERE u.id = ?
		  AND COALESCE(TRIM(u."group"), '') <> ''
		LIMIT 1
	`, normalizedUserID).Row())
	if err != nil {
		return "", err
	}
	return groupID, nil
}

func backfillReconciliationBalanceOrderGroupsWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&TopupOrder{}, &GroupCatalog{}); err != nil {
		return err
	}
	orders := make([]TopupOrder, 0)
	if err := db.
		Where("business_type = ?", TopupOrderBusinessBalance).
		Where("credit_origin = ?", TopupOrderCreditOriginReconcile).
		Where("COALESCE(TRIM(group_id), '') = ''").
		Where("COALESCE(TRIM(provider_name), '') = ?", "migration").
		Where("transaction_id LIKE ?", "balance-reconciliation-%").
		Order("created_at asc, id asc").
		Find(&orders).Error; err != nil {
		return err
	}
	if len(orders) == 0 {
		return nil
	}
	now := helper.GetTimestamp()
	for _, order := range orders {
		userID := strings.TrimSpace(order.UserID)
		if userID == "" {
			continue
		}
		groupID, err := resolveEnabledUserCurrentGroupIDWithDB(db, userID)
		if err != nil {
			return err
		}
		if groupID == "" {
			continue
		}
		if err := db.Model(&TopupOrder{}).
			Where("id = ?", order.Id).
			Updates(map[string]any{
				"group_id":   groupID,
				"updated_at": now,
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

func migrateServicePackageScopeAndUsageCountersWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&ServicePackage{}, &UserPackageSubscription{}, &UserPackageUsageCounter{}); err != nil {
		return err
	}
	if err := backfillServicePackageScopeFieldsWithDB(db); err != nil {
		return err
	}
	return backfillUserPackageSubscriptionScopeFieldsWithDB(db)
}

func migrateEntitlementConcurrencyWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&TopupPlan{}, &TopupOrder{}, &EntitlementConcurrencyCounter{}); err != nil {
		return err
	}
	if err := db.Exec(`
		UPDATE topup_plans
		SET
			max_concurrency_per_user = CASE
				WHEN COALESCE(max_concurrency_per_user, 0) < 0 THEN 0
				ELSE COALESCE(max_concurrency_per_user, 0)
			END,
			max_concurrency_per_package = CASE
				WHEN COALESCE(max_concurrency_per_package, 0) < 0 THEN 0
				ELSE COALESCE(max_concurrency_per_package, 0)
			END
	`).Error; err != nil {
		return err
	}
	return db.Exec(`
		UPDATE topup_orders AS o
		SET
			group_id = CASE
				WHEN COALESCE(TRIM(o.group_id), '') = '' THEN COALESCE(NULLIF(TRIM(p.group_id), ''), '')
				ELSE o.group_id
			END,
			max_concurrency_per_user = CASE
				WHEN COALESCE(o.max_concurrency_per_user, 0) = 0 AND COALESCE(p.max_concurrency_per_user, 0) < 0 THEN 0
				WHEN COALESCE(o.max_concurrency_per_user, 0) = 0 THEN COALESCE(p.max_concurrency_per_user, 0)
				WHEN o.max_concurrency_per_user < 0 THEN 0
				ELSE o.max_concurrency_per_user
			END,
			max_concurrency_per_package = CASE
				WHEN COALESCE(o.max_concurrency_per_package, 0) = 0 AND COALESCE(p.max_concurrency_per_package, 0) < 0 THEN 0
				WHEN COALESCE(o.max_concurrency_per_package, 0) = 0 THEN COALESCE(p.max_concurrency_per_package, 0)
				WHEN o.max_concurrency_per_package < 0 THEN 0
				ELSE o.max_concurrency_per_package
			END
		FROM topup_plans p
		WHERE p.id = o.topup_plan_id
	`).Error
}

func backfillServicePackageScopeFieldsWithDB(db *gorm.DB) error {
	if err := db.Exec(`
		UPDATE service_packages
		SET
			package_type = CASE
				WHEN COALESCE(TRIM(package_type), '') = '' THEN ?
				ELSE package_type
			END,
			scope_type = ?,
			scope_provider = '',
			scope_model = '',
			scope_endpoint = '',
			quota_metric = CASE
				WHEN COALESCE(TRIM(quota_metric), '') = '' THEN ?
				ELSE quota_metric
			END,
			period_type = CASE
				WHEN COALESCE(TRIM(period_type), '') = '' THEN ?
				ELSE period_type
			END,
			period_limit = CASE
				WHEN COALESCE(period_limit, 0) = 0 AND COALESCE(daily_quota_limit, 0) > 0 THEN daily_quota_limit
				ELSE COALESCE(period_limit, 0)
			END,
			max_concurrency_per_user = CASE
				WHEN COALESCE(max_concurrency_per_user, 0) < 0 THEN 0
				ELSE COALESCE(max_concurrency_per_user, 0)
			END,
			max_concurrency_per_package = CASE
				WHEN COALESCE(max_concurrency_per_package, 0) < 0 THEN 0
				ELSE COALESCE(max_concurrency_per_package, 0)
			END,
			allow_balance_fallback = CASE
				WHEN COALESCE(TRIM(package_type), '') IN ('', ?) AND COALESCE(TRIM(quota_metric), '') IN ('', ?) THEN TRUE
				ELSE COALESCE(allow_balance_fallback, FALSE)
			END
	`,
		ServicePackageTypeYYCQuota,
		ServicePackageScopeAll,
		ServicePackageQuotaMetricYYC,
		ServicePackagePeriodDaily,
		ServicePackageTypeYYCQuota,
		ServicePackageQuotaMetricYYC,
	).Error; err != nil {
		return err
	}
	return nil
}

func backfillUserPackageSubscriptionScopeFieldsWithDB(db *gorm.DB) error {
	if err := db.Exec(`
		UPDATE user_package_subscriptions AS s
		SET
			package_type = CASE
				WHEN COALESCE(TRIM(s.package_type), '') = '' THEN COALESCE(NULLIF(TRIM(p.package_type), ''), ?)
				ELSE s.package_type
			END,
			scope_type = ?,
			scope_provider = '',
			scope_model = '',
			scope_endpoint = '',
			quota_metric = CASE
				WHEN COALESCE(TRIM(s.quota_metric), '') = '' THEN COALESCE(NULLIF(TRIM(p.quota_metric), ''), ?)
				ELSE s.quota_metric
			END,
			period_type = CASE
				WHEN COALESCE(TRIM(s.period_type), '') = '' THEN COALESCE(NULLIF(TRIM(p.period_type), ''), ?)
				ELSE s.period_type
			END,
			period_limit = CASE
				WHEN COALESCE(s.period_limit, 0) = 0 AND COALESCE(p.period_limit, 0) > 0 THEN p.period_limit
				WHEN COALESCE(s.period_limit, 0) = 0 AND COALESCE(s.daily_quota_limit, 0) > 0 THEN s.daily_quota_limit
				ELSE COALESCE(s.period_limit, 0)
			END,
			max_concurrency_per_user = CASE
				WHEN COALESCE(s.max_concurrency_per_user, 0) = 0 AND COALESCE(p.max_concurrency_per_user, 0) < 0 THEN 0
				WHEN COALESCE(s.max_concurrency_per_user, 0) = 0 THEN COALESCE(p.max_concurrency_per_user, 0)
				WHEN s.max_concurrency_per_user < 0 THEN 0
				ELSE s.max_concurrency_per_user
			END,
			max_concurrency_per_package = CASE
				WHEN COALESCE(s.max_concurrency_per_package, 0) = 0 AND COALESCE(p.max_concurrency_per_package, 0) < 0 THEN 0
				WHEN COALESCE(s.max_concurrency_per_package, 0) = 0 THEN COALESCE(p.max_concurrency_per_package, 0)
				WHEN s.max_concurrency_per_package < 0 THEN 0
				ELSE s.max_concurrency_per_package
			END,
			allow_balance_fallback = CASE
				WHEN COALESCE(TRIM(s.package_type), '') IN ('', ?) AND COALESCE(TRIM(s.quota_metric), '') IN ('', ?) THEN TRUE
				ELSE COALESCE(s.allow_balance_fallback, p.allow_balance_fallback, FALSE)
			END
		FROM service_packages p
		WHERE p.id = s.package_id
	`,
		ServicePackageTypeYYCQuota,
		ServicePackageScopeAll,
		ServicePackageQuotaMetricYYC,
		ServicePackagePeriodDaily,
		ServicePackageTypeYYCQuota,
		ServicePackageQuotaMetricYYC,
	).Error; err != nil {
		return err
	}
	return db.Exec(`
		UPDATE user_package_subscriptions
		SET
			package_type = CASE
				WHEN COALESCE(TRIM(package_type), '') = '' THEN ?
				ELSE package_type
			END,
			scope_type = ?,
			scope_provider = '',
			scope_model = '',
			scope_endpoint = '',
			quota_metric = CASE
				WHEN COALESCE(TRIM(quota_metric), '') = '' THEN ?
				ELSE quota_metric
			END,
			period_type = CASE
				WHEN COALESCE(TRIM(period_type), '') = '' THEN ?
				ELSE period_type
			END,
			period_limit = CASE
				WHEN COALESCE(period_limit, 0) = 0 AND COALESCE(daily_quota_limit, 0) > 0 THEN daily_quota_limit
				ELSE COALESCE(period_limit, 0)
			END,
			max_concurrency_per_user = CASE
				WHEN COALESCE(max_concurrency_per_user, 0) < 0 THEN 0
				ELSE COALESCE(max_concurrency_per_user, 0)
			END,
			max_concurrency_per_package = CASE
				WHEN COALESCE(max_concurrency_per_package, 0) < 0 THEN 0
				ELSE COALESCE(max_concurrency_per_package, 0)
			END,
			allow_balance_fallback = CASE
				WHEN COALESCE(TRIM(package_type), '') IN ('', ?) AND COALESCE(TRIM(quota_metric), '') IN ('', ?) THEN TRUE
				ELSE COALESCE(allow_balance_fallback, FALSE)
			END
	`,
		ServicePackageTypeYYCQuota,
		ServicePackageScopeAll,
		ServicePackageQuotaMetricYYC,
		ServicePackagePeriodDaily,
		ServicePackageTypeYYCQuota,
		ServicePackageQuotaMetricYYC,
	).Error
}

func ensureProcurementCostTablesWithDB(db *gorm.DB) error {
	return db.AutoMigrate(&ChannelProcurementBatch{}, &RequestProcurementConsumption{})
}

func ensureUserWalletAddressCaseInsensitiveUniqueWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&WalletAddressCleanupAuditLog{}); err != nil {
		return err
	}
	if err := cleanupDuplicateWalletAddressesWithDB(db); err != nil {
		return err
	}
	if err := db.Exec(
		"UPDATE users SET wallet_address = LOWER(TRIM(wallet_address)) WHERE wallet_address IS NOT NULL AND TRIM(wallet_address) <> '' AND wallet_address <> LOWER(TRIM(wallet_address))",
	).Error; err != nil {
		return err
	}
	if err := db.Exec(
		"UPDATE users SET wallet_address = NULL WHERE wallet_address IS NOT NULL AND TRIM(wallet_address) = ''",
	).Error; err != nil {
		return err
	}
	if db.Dialector != nil && db.Dialector.Name() == "postgres" {
		if err := db.Exec(
			"CREATE UNIQUE INDEX IF NOT EXISTS idx_users_wallet_address_lower_unique ON users ((LOWER(TRIM(wallet_address)))) WHERE wallet_address IS NOT NULL AND TRIM(wallet_address) <> ''",
		).Error; err != nil {
			return err
		}
	}
	return nil
}

type walletAddressCleanupCandidate struct {
	ID                      string `gorm:"column:id"`
	WalletAddress           string `gorm:"column:wallet_address"`
	NormalizedWalletAddress string `gorm:"column:normalized_wallet_address"`
	Role                    int    `gorm:"column:role"`
	Status                  int    `gorm:"column:status"`
	CreatedAt               int64  `gorm:"column:created_at"`
}

func cleanupDuplicateWalletAddressesWithDB(db *gorm.DB) error {
	candidates := make([]walletAddressCleanupCandidate, 0)
	if err := db.Table("users").
		Select("id, wallet_address, LOWER(TRIM(wallet_address)) AS normalized_wallet_address, role, status, created_at").
		Where("wallet_address IS NOT NULL AND TRIM(wallet_address) <> ''").
		Order("LOWER(TRIM(wallet_address)) ASC, status ASC, created_at ASC, id ASC").
		Scan(&candidates).Error; err != nil {
		return err
	}
	grouped := make(map[string][]walletAddressCleanupCandidate)
	for _, candidate := range candidates {
		normalized := NormalizeWalletAddress(candidate.NormalizedWalletAddress)
		if normalized == "" {
			continue
		}
		candidate.NormalizedWalletAddress = normalized
		grouped[normalized] = append(grouped[normalized], candidate)
	}
	now := helper.GetTimestamp()
	for normalized, rows := range grouped {
		if len(rows) <= 1 {
			continue
		}
		kept := selectWalletAddressDuplicateKeeper(rows)
		for _, row := range rows {
			if row.ID == kept.ID {
				continue
			}
			if err := db.Create(&WalletAddressCleanupAuditLog{
				Id:                      random.GetUUID(),
				NormalizedWalletAddress: normalized,
				OriginalWalletAddress:   strings.TrimSpace(row.WalletAddress),
				UserID:                  row.ID,
				KeptUserID:              kept.ID,
				Reason:                  "duplicate_wallet_address",
				CreatedAt:               now,
			}).Error; err != nil {
				return err
			}
			if err := db.Model(&User{}).
				Where("id = ?", row.ID).
				Updates(map[string]any{
					"wallet_address": nil,
					"updated_at":     now,
				}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func selectWalletAddressDuplicateKeeper(rows []walletAddressCleanupCandidate) walletAddressCleanupCandidate {
	if len(rows) == 0 {
		return walletAddressCleanupCandidate{}
	}
	kept := rows[0]
	for _, row := range rows[1:] {
		if walletAddressCleanupCandidateLess(row, kept) {
			kept = row
		}
	}
	return kept
}

func walletAddressCleanupCandidateLess(left walletAddressCleanupCandidate, right walletAddressCleanupCandidate) bool {
	leftRoot := IsRootWalletAddress(left.WalletAddress)
	rightRoot := IsRootWalletAddress(right.WalletAddress)
	if leftRoot != rightRoot {
		return leftRoot
	}
	leftStatusRank := walletAddressStatusKeeperRank(left.Status)
	rightStatusRank := walletAddressStatusKeeperRank(right.Status)
	if leftStatusRank != rightStatusRank {
		return leftStatusRank < rightStatusRank
	}
	if left.CreatedAt != right.CreatedAt {
		if left.CreatedAt <= 0 {
			return false
		}
		if right.CreatedAt <= 0 {
			return true
		}
		return left.CreatedAt < right.CreatedAt
	}
	return strings.TrimSpace(left.ID) < strings.TrimSpace(right.ID)
}

func walletAddressStatusKeeperRank(status int) int {
	switch status {
	case UserStatusEnabled:
		return 0
	case UserStatusDisabled:
		return 1
	case UserStatusDeleted:
		return 3
	default:
		return 2
	}
}

func volcengineOldModelNameToOfficialModelMap() map[string]string {
	return map[string]string{
		"doubao-seed-2.0-pro":          "doubao-seed-2-0-pro-260215",
		"doubao-seed-2.0-lite":         "doubao-seed-2-0-lite-260428",
		"doubao-seed-2.0-mini":         "doubao-seed-2-0-mini-260428",
		"doubao-seed-2.0-code":         "doubao-seed-2-0-code-preview-260215",
		"doubao-seed-1.8":              "doubao-seed-1-8-251228",
		"doubao-seed-1.6-vision":       "doubao-seed-1-6-vision-250815",
		"doubao-seed-code":             "doubao-seed-code-preview-251028",
		"doubao-seed-translation":      "doubao-seed-translation-250915",
		"doubao-seed-character":        "doubao-seed-character-251128",
		"doubao-embedding-vision":      "doubao-embedding-vision-251215",
		"doubao-seedream-5.0-lite":     "doubao-seedream-5-0-lite-260128",
		"doubao-seedream-4.5":          "doubao-seedream-4-5-251128",
		"doubao-seedream-4.0":          "doubao-seedream-4-0-250828",
		"doubao-seedance-2.0":          "doubao-seedance-2-0-260128",
		"doubao-seedance-2.0-fast":     "doubao-seedance-2-0-fast-260128",
		"doubao-seedance-1.5-pro":      "doubao-seedance-1-5-pro-251215",
		"doubao-seedance-1.0-pro":      "doubao-seedance-1-0-pro-250528",
		"doubao-seedance-1.0-pro-fast": "doubao-seedance-1-0-pro-fast-251015",
	}
}

func renameVolcengineOldModelNamesWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	channelIDs := db.Model(&PlatformChannel{}).Select("id").Where("protocol IN ?", []string{"doubao", "volcengine"})
	for oldModelName, officialModel := range volcengineOldModelNameToOfficialModelMap() {
		for _, tableName := range []string{
			ChannelModelsTableName,
			ChannelModelEndpointsTableName,
			ChannelModelEndpointTestResultsTableName,
			ChannelModelSyncResultsTableName,
			ChannelTestsTableName,
			ChannelModelPriceComponentsTableName,
			ChannelModelEndpointPoliciesTableName,
		} {
			if err := db.Table(tableName).
				Where("channel_id IN (?)", channelIDs).
				Where("model = ?", oldModelName).
				Updates(map[string]any{"model": officialModel}).Error; err != nil {
				return err
			}
		}
		for _, tableName := range []string{
			ChannelModelsTableName,
			ChannelModelEndpointTestResultsTableName,
			ChannelModelSyncResultsTableName,
			ChannelTestsTableName,
		} {
			if err := db.Table(tableName).
				Where("channel_id IN (?)", channelIDs).
				Where("upstream_model = ? OR upstream_model = ?", oldModelName, officialModel).
				Updates(map[string]any{"upstream_model": officialModel}).Error; err != nil {
				return err
			}
		}
		if err := db.Table(GroupModelChannelsTableName).
			Where("provider = ?", "volcengine").
			Where("upstream_model = ? OR upstream_model = ?", oldModelName, officialModel).
			Updates(map[string]any{"upstream_model": officialModel}).Error; err != nil {
			return err
		}
		for _, tableName := range []string{
			GroupModelsTableName,
			GroupModelChannelsTableName,
		} {
			if err := db.Table(tableName).
				Where("provider = ?", "volcengine").
				Where("model = ?", oldModelName).
				Updates(map[string]any{"model": officialModel}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func cleanupChannelEndpointBaselineWithDB(db *gorm.DB, channelProtocol string, provider string, assignAllRows bool) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	normalizedProtocol := relaychannel.NormalizeProtocolName(channelProtocol)
	normalizedProvider := NormalizeGroupModelProviderValue(provider)
	if normalizedProtocol == "" || normalizedProvider == "" {
		return nil
	}
	channels := make([]PlatformChannel, 0)
	if err := db.
		Select("id").
		Where("protocol = ?", normalizedProtocol).
		Find(&channels).Error; err != nil {
		return err
	}
	for _, channel := range channels {
		channelID := strings.TrimSpace(channel.Id)
		if channelID == "" {
			continue
		}
		rows, err := listChannelModelRowsByChannelIDWithDB(db, channelID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		modelNames := channelModelProviderLookupCandidates(rows)
		endpointsByModel, err := LoadProviderModelEndpointMapByModelsWithDB(db, normalizedProvider, modelNames)
		if err != nil {
			return err
		}
		if len(endpointsByModel) == 0 {
			continue
		}
		providerEndpoints := make(map[string][]string, len(endpointsByModel))
		for modelName, endpoints := range endpointsByModel {
			key := buildProviderModelEndpointKey(normalizedProvider, modelName)
			if key == "" {
				continue
			}
			providerEndpoints[key] = endpoints
		}
		now := helper.GetTimestamp()
		changed := false
		for idx := range rows {
			if !assignAllRows && !channelModelMatchesProviderEndpointBaseline(rows[idx], normalizedProvider, providerEndpoints) {
				continue
			}
			rows[idx].Provider = normalizedProvider
			supportedEndpoints := resolveProviderEndpointCandidatesForChannelModel(rows[idx], providerEndpoints)
			currentEndpoint := NormalizeRequestedChannelModelEndpoint(rows[idx].Endpoint)
			if len(supportedEndpoints) > 0 && !channelModelEndpointInSet(currentEndpoint, supportedEndpoints) {
				rows[idx].Endpoint = supportedEndpoints[0]
			}
			changed = true
			if err := db.Model(&ChannelModel{}).
				Where("channel_id = ? AND model = ?", channelID, rows[idx].Model).
				Updates(map[string]any{
					"provider":   rows[idx].Provider,
					"endpoint":   rows[idx].Endpoint,
					"updated_at": now,
				}).Error; err != nil {
				return err
			}
		}
		if !changed {
			continue
		}
		if err := SyncChannelModelEndpointsWithDB(db, channelID, rows); err != nil {
			return err
		}
	}
	return nil
}

func renameDoubaoProtocolToVolcengineWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	now := helper.GetTimestamp()
	if err := db.Model(&PlatformChannel{}).
		Where("protocol = ?", "doubao").
		Update("protocol", "volcengine").Error; err != nil {
		return err
	}

	legacyCatalog := ChannelProtocolCatalog{}
	err := db.Where("name = ?", "doubao").First(&legacyCatalog).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		if legacyCatalog.ProtocolID == 0 {
			legacyCatalog.ProtocolID = relaychannel.VolcEngine
		}
		if strings.TrimSpace(legacyCatalog.Label) == "" {
			legacyCatalog.Label = "VolcEngine"
		}
		if strings.TrimSpace(legacyCatalog.Color) == "" {
			legacyCatalog.Color = "blue"
		}
		if strings.TrimSpace(legacyCatalog.Description) == "" {
			legacyCatalog.Description = "Volcengine Ark"
		}
		legacyCatalog.Name = "volcengine"
		legacyCatalog.UpdatedAt = now
		if err := db.Where("name = ?", "doubao").Delete(&ChannelProtocolCatalog{}).Error; err != nil {
			return err
		}
	}

	catalogItem := ChannelProtocolCatalog{
		Name:        "volcengine",
		ProtocolID:  relaychannel.VolcEngine,
		Label:       "VolcEngine",
		Color:       "blue",
		Description: "Volcengine Ark",
		Source:      "default",
		Enabled:     true,
		SortOrder:   10,
		UpdatedAt:   now,
	}
	return db.Where("name = ?", catalogItem.Name).Assign(map[string]any{
		"id":          catalogItem.ProtocolID,
		"label":       catalogItem.Label,
		"color":       catalogItem.Color,
		"description": catalogItem.Description,
		"source":      catalogItem.Source,
		"enabled":     catalogItem.Enabled,
		"sort_order":  catalogItem.SortOrder,
		"updated_at":  catalogItem.UpdatedAt,
	}).FirstOrCreate(&catalogItem).Error
}

func renameVolcengineRealtimeChannelsToVolcengineWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	return db.Model(&PlatformChannel{}).
		Where("protocol = ?", "volcengine-realtime").
		Update("protocol", "volcengine").Error
}

func channelModelMatchesProviderEndpointBaseline(row ChannelModel, provider string, providerEndpoints map[string][]string) bool {
	if NormalizeGroupModelProviderValue(row.Provider) == NormalizeGroupModelProviderValue(provider) {
		return true
	}
	normalized := row
	normalizeChannelModelRow(&normalized)
	for _, modelName := range NormalizeProviderLookupCandidates(normalized.Model, normalized.UpstreamModel) {
		key := buildProviderModelEndpointKey(provider, modelName)
		if len(providerEndpoints[key]) > 0 {
			return true
		}
	}
	return false
}

func channelModelEndpointInSet(endpoint string, candidates []string) bool {
	normalizedEndpoint := NormalizeRequestedChannelModelEndpoint(endpoint)
	if normalizedEndpoint == "" {
		return false
	}
	for _, candidate := range candidates {
		if normalizedEndpoint == NormalizeRequestedChannelModelEndpoint(candidate) {
			return true
		}
	}
	return false
}

func backfillProviderModelTagsWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&ProviderModel{}); err != nil {
		return err
	}
	type providerModelTagBackfillRow struct {
		Provider string `gorm:"column:provider"`
		Model    string `gorm:"column:model"`
		Type     string `gorm:"column:type"`
		Tags     string `gorm:"column:tags"`
	}
	rows := make([]providerModelTagBackfillRow, 0)
	query := db.Table(ProviderModelsTableName).Select("provider", "model", "tags")
	if db.Migrator().HasColumn(ProviderModelsTableName, "type") {
		query = db.Table(ProviderModelsTableName).Select("provider", "model", "type", "tags")
	}
	if err := query.Find(&rows).Error; err != nil {
		return err
	}
	now := helper.GetTimestamp()
	for _, row := range rows {
		nextTags := joinProviderModelTags(row.Model, append([]string{row.Type}, splitProviderModelTags(row.Tags)...))
		if strings.TrimSpace(row.Tags) == nextTags {
			continue
		}
		if err := db.Model(&ProviderModel{}).
			Where("provider = ? AND model = ?", row.Provider, row.Model).
			Updates(map[string]interface{}{
				"tags":       nextTags,
				"updated_at": now,
			}).Error; err != nil {
			return err
		}
	}
	if db.Migrator().HasColumn(ProviderModelsTableName, "type") {
		if err := db.Migrator().DropColumn(ProviderModelsTableName, "type"); err != nil {
			return err
		}
	}
	return nil
}

func backfillOpenAITextProviderModelEndpointCandidatesWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&ProviderModel{}); err != nil {
		return err
	}
	rows := make([]ProviderModel, 0)
	if err := db.
		Where("provider = ?", "openai").
		Find(&rows).Error; err != nil {
		return err
	}
	now := helper.GetTimestamp()
	for _, row := range rows {
		if ProviderModelTypeFromTags(splitProviderModelTags(row.Tags)) != ProviderModelTypeText {
			continue
		}
		nextEndpoints := openAITextProviderModelEndpointCandidates(row.SupportedEndpoints)
		if strings.TrimSpace(row.SupportedEndpoints) == nextEndpoints {
			continue
		}
		if err := db.Model(&ProviderModel{}).
			Where("provider = ? AND model = ?", row.Provider, row.Model).
			Updates(map[string]interface{}{
				"supported_endpoints": nextEndpoints,
				"updated_at":          now,
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

func openAITextProviderModelEndpointCandidates(raw string) string {
	endpoints := splitProviderModelSupportedEndpoints(raw)
	endpoints = append(endpoints, ChannelModelEndpointResponses, ChannelModelEndpointChat)
	return joinProviderModelSupportedEndpoints(ProviderModelTypeText, endpoints)
}

func backfillLogRouteModelNamesWithDB(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if err := db.AutoMigrate(&Log{}); err != nil {
		return err
	}
	if err := db.Exec(`
		UPDATE event_logs
		SET request_model_name = model_name
		WHERE COALESCE(TRIM(request_model_name), '') = ''
		  AND COALESCE(TRIM(model_name), '') <> ''
	`).Error; err != nil {
		return err
	}
	return db.Exec(`
		UPDATE event_logs
		SET actual_model_name = model_name
		WHERE COALESCE(TRIM(actual_model_name), '') = ''
		  AND COALESCE(TRIM(model_name), '') <> ''
	`).Error
}

func logVersionedMigrations() []versionedMigration {
	return []versionedMigration{
		{
			Version:     "202609231030_log_personal_provider_routing",
			Description: "add personal provider route source fields to request logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202603101930_log_baseline_v6",
			Description: "baseline: create current log schema",
			Up: func(tx *gorm.DB) error {
				return runLogBaselineMigrationWithDB(tx)
			},
		},
		{
			Version:     "202603201030_log_event_log_group_id",
			Description: "add group_id index column to event logs in log database",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202603311200_log_user_quota_usage_fields",
			Description: "add user quota usage fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202603311900_log_billing_snapshots",
			Description: "add billing snapshot fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202604031500_log_billing_source",
			Description: "add billing source field to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202605101230_log_billing_observability",
			Description: "add billing observability fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202605231130_log_normalize_provider_pricing_sources",
			Description: "rewrite legacy provider pricing source provider_default rows to provider_migration in log database",
			Up: func(tx *gorm.DB) error {
				return normalizeProviderPricingLegacySourcesWithDB(tx)
			},
		},
		{
			Version:     "202605281030_log_token_estimate_observability",
			Description: "add token estimate observability fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202605300830_log_token_estimate_observability_columns",
			Description: "add missing token estimate estimator fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202606171040_log_procurement_cost_snapshot",
			Description: "add procurement cost and gross margin fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202606241910_log_route_observability",
			Description: "add route and fallback observability fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202607061030_log_text_cache_billing_observability",
			Description: "add text cache billing fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202607061430_log_text_estimate_delta_observability",
			Description: "add text preconsume estimate delta fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202607081130_log_backfill_route_model_names",
			Description: "backfill explicit request and actual model names for historical event logs",
			Up: func(tx *gorm.DB) error {
				return backfillLogRouteModelNamesWithDB(tx)
			},
		},
		{
			Version:     "202607111430_log_billing_source_details",
			Description: "add concrete billing source fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202607161200_log_pricing_decision_snapshot",
			Description: "add pricing decision and cost floor fields to consume logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202607231000_log_quota_bigint",
			Description: "widen event log quota to bigint so large redemption credits are recorded exactly",
			Up: func(tx *gorm.DB) error {
				if !tx.Migrator().HasTable(&Log{}) {
					return tx.AutoMigrate(&Log{})
				}
				return tx.Migrator().AlterColumn(&Log{}, "Quota")
			},
		},
		{
			Version:     "202608031430_log_route_decision",
			Description: "add structured initial and final route decision to request logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202608041000_log_billing_decision",
			Description: "add structured billing decision to request logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202608051000_log_procurement_retry_metadata",
			Description: "add procurement retry operator metadata to request logs",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202609121000_drop_event_log_finance_columns",
			Description: "remove normalized finance fields from event logs after full-history verification",
			Up: func(tx *gorm.DB) error {
				return DropFinanceColumnsWithDB(tx, 0, 0)
			},
		},
		{
			Version:     "202609121030_drop_obsolete_event_log_finance_columns",
			Description: "remove pre-normalization CNY and YYC columns from event logs",
			Up: func(tx *gorm.DB) error {
				return DropObsoleteEventLogFinanceColumnsWithDB(tx)
			},
		},
		{
			Version:     "202609161000_log_provider_snapshot",
			Description: "record selected provider in request logs for audit and reporting",
			Up: func(tx *gorm.DB) error {
				return tx.AutoMigrate(&Log{})
			},
		},
		{
			Version:     "202609281000_event_log_analytics_indexes",
			Description: "add composite and model-expression indexes on event_logs for dashboards, billing reports, and log lists",
			Up: func(tx *gorm.DB) error {
				return ensureEventLogAnalyticsIndexesWithDB(tx)
			},
		},
	}
}

func runLogVersionedMigrations(db *gorm.DB) error {
	return runVersionedMigrations(db, migrationScopeLog, logVersionedMigrations())
}

func ensureLogVersionedMigrationsCurrent(db *gorm.DB) error {
	return ensureVersionedMigrationsCurrent(db, migrationScopeLog, logVersionedMigrations())
}

func runVersionedMigrations(db *gorm.DB, scope string, migrations []versionedMigration) error {
	if db != nil && db.Dialector.Name() == "postgres" {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(719883, hashtext(?))", scope).Error; err != nil {
				return err
			}
			return runVersionedMigrationsUnlocked(tx, scope, migrations)
		})
	}
	return runVersionedMigrationsUnlocked(db, scope, migrations)
}

func ensureVersionedMigrationsCurrent(db *gorm.DB, scope string, migrations []versionedMigration) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	keepVersions, err := configuredMigrationVersions(migrations)
	if err != nil {
		return err
	}
	if !db.Migrator().HasTable(&SchemaMigration{}) {
		return fmt.Errorf("migration table %s is missing", SchemaMigration{}.TableName())
	}
	var applied []SchemaMigration
	if err := db.Where("scope = ?", scope).Find(&applied).Error; err != nil {
		return err
	}
	appliedSet := make(map[string]struct{}, len(applied))
	for _, item := range applied {
		appliedSet[item.Version] = struct{}{}
	}
	missing := make([]string, 0)
	for _, version := range keepVersions {
		if _, ok := appliedSet[version]; !ok {
			missing = append(missing, version)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("database schema is missing migrations for %s: %s", scope, strings.Join(missing, ", "))
	}
	return nil
}

func runVersionedMigrationsUnlocked(db *gorm.DB, scope string, migrations []versionedMigration) error {
	if db == nil {
		return fmt.Errorf("database handle is nil")
	}
	if strings.TrimSpace(scope) == "" {
		return fmt.Errorf("migration scope cannot be empty")
	}
	keepVersions, err := configuredMigrationVersions(migrations)
	if err != nil {
		return err
	}
	// Run migrations without prepared statements. Schema changes can invalidate
	// cached plans for queries such as SELECT *, especially when columns are dropped.
	migrationDB := db.Session(&gorm.Session{
		NewDB:       true,
		PrepareStmt: false,
	})
	if err := migrationDB.AutoMigrate(&SchemaMigration{}); err != nil {
		return err
	}

	applied := make([]SchemaMigration, 0)
	if err := migrationDB.Where("scope = ?", scope).Find(&applied).Error; err != nil {
		return err
	}
	appliedSet := make(map[string]struct{}, len(applied))
	for _, item := range applied {
		appliedSet[item.Version] = struct{}{}
	}

	for _, migration := range migrations {
		if migration.Up == nil {
			return fmt.Errorf("migration %s has nil up function", migration.Version)
		}
		if _, ok := appliedSet[migration.Version]; ok {
			continue
		}

		logger.SysLogf("migration[%s] applying %s (%s)", scope, migration.Version, migration.Description)
		err := migrationDB.Transaction(func(tx *gorm.DB) error {
			if err := migration.Up(tx); err != nil {
				return err
			}
			record := SchemaMigration{
				Scope:       scope,
				Version:     migration.Version,
				Description: migration.Description,
				AppliedAt:   helper.GetTimestamp(),
			}
			return tx.Create(&record).Error
		})
		if err != nil {
			return fmt.Errorf("migration[%s] failed at %s: %w", scope, migration.Version, err)
		}
		logger.SysLogf("migration[%s] applied %s", scope, migration.Version)
	}
	return cleanupObsoleteSchemaMigrations(migrationDB, scope, keepVersions)
}

func configuredMigrationVersions(migrations []versionedMigration) ([]string, error) {
	if len(migrations) == 0 {
		return nil, fmt.Errorf("no migrations configured")
	}
	seen := make(map[string]struct{}, len(migrations))
	versions := make([]string, 0, len(migrations))
	for _, migration := range migrations {
		version := strings.TrimSpace(migration.Version)
		if version == "" {
			return nil, fmt.Errorf("migration version cannot be empty")
		}
		if _, ok := seen[version]; ok {
			return nil, fmt.Errorf("duplicate migration version: %s", version)
		}
		seen[version] = struct{}{}
		versions = append(versions, version)
	}
	return versions, nil
}

func cleanupObsoleteSchemaMigrations(db *gorm.DB, scope string, keepVersions []string) error {
	if db == nil {
		return nil
	}
	if len(keepVersions) == 0 {
		return fmt.Errorf("no migration versions configured for scope %s", scope)
	}
	result := db.Where("scope = ? AND version NOT IN ?", scope, keepVersions).Delete(&SchemaMigration{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		logger.SysLogf("migration[%s] removed %d obsolete schema_migrations rows", scope, result.RowsAffected)
	}
	return nil
}
