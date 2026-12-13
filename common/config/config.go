package config

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// RuntimeMode selects which responsibilities a Router process owns. An empty
// mode keeps the historical node.type behavior until the compatibility path is
// removed in a later release.
type RuntimeMode string

const (
	RuntimeModeLegacy  RuntimeMode = "legacy"
	RuntimeModeMigrate RuntimeMode = "migrate"
	RuntimeModeAPI     RuntimeMode = "api"
	RuntimeModeWorker  RuntimeMode = "worker"
)

var SystemName = "Router"
var ServerAddress = "http://localhost:3011"
var Footer = ""
var Logo = ""
var TopUpMode = ""
var TopUpLink = ""
var TopUpAPICreateURL = ""
var TopUpAPIQueryURL = ""
var TopUpAPIUniacid = 1
var TopUpMerchantApp = "router"
var TopUpAPITimeoutSeconds = 15
var TopUpSignSecret = ""
var TopUpCallbackToken = ""
var TopUpNodeURL = ""
var TopUpNodeMerchantID = ""
var TopUpNodeMerchantSecret = ""
var ChatLink = ""
var QuotaPerUnit = 500 * 1000.0 // $0.002 / 1K tokens
var FXAutoSyncEnabled = false
var FXAutoSyncIntervalSeconds = 6 * 60 * 60
var FXAutoSyncProvider = "frankfurter"
var FXAutoSyncLastRunAt int64 = 0
var FXAutoSyncLastSuccessAt int64 = 0
var FXAutoSyncLastError = ""
var FXAutoSyncConsecutiveFailures = 0
var ChannelBillingAutoRefreshEnabled = true
var ChannelBillingAutoRefreshIntervalSeconds = 30 * 60
var ChannelBillingAutoRefreshLastRunAt int64 = 0
var BillingServiceBaseURL = ""
var BillingServiceAPIKey = ""
var BillingServiceTimeoutSeconds = 20
var BillingTargetMargin = 0.0
var BillingRiskBuffer = 0.0

// BillingServiceCostRateFloorEnabled gates the online cost floor's use of cached
// billing-service cost quotes. Off by default (zero behavior change vs. local
// procurement). A channel-level override on the billing profile may opt in for
// specific channels even when the global flag is off; the flag only governs
// channels without an override.
var BillingServiceCostRateFloorEnabled = false

// BillingServiceCostRateFloorTTLSeconds is the freshness window for a cached
// service quote. Quotes older than this are ignored and the floor falls back to
// the local procurement path. 0 disables the floor entirely (parity with off).
var BillingServiceCostRateFloorTTLSeconds int64 = 900

// YeYing wallet identity login configuration, loaded from the identity section in config.yaml.
var IdentityNodeURL = ""
var IdentityAppID = ""
var IdentityCallbackURL = ""

// Any options with "Secret", "Token" in its key won't be return by GetOptions

var CookieSecret = uuid.New().String()

var OptionMap map[string]string
var OptionMapRWMutex sync.RWMutex

var ItemsPerPage = 10
var MaxRecentItems = 100

var PasswordLoginEnabled = true
var PasswordRegisterEnabled = true
var EmailVerificationEnabled = false
var GitHubOAuthEnabled = false
var OidcEnabled = false
var WeChatAuthEnabled = false
var TurnstileCheckEnabled = false
var RegisterEnabled = true

var EmailDomainRestrictionEnabled = false
var EmailDomainWhitelist = []string{
	"gmail.com",
	"163.com",
	"126.com",
	"qq.com",
	"outlook.com",
	"hotmail.com",
	"icloud.com",
	"yahoo.com",
	"foxmail.com",
}

var DebugEnabled = false
var DebugSQLEnabled = false
var MemoryCacheEnabled = false

var LogConsumeEnabled = true

var SMTPServer = ""
var SMTPPort = 587
var SMTPAccount = ""
var SMTPFrom = ""
var SMTPToken = ""
var UserBalanceLowNotificationThreshold int64

var GitHubClientId = ""
var GitHubClientSecret = ""

var LarkClientId = ""
var LarkClientSecret = ""

var OidcClientId = ""
var OidcClientSecret = ""
var OidcWellKnown = ""
var OidcAuthorizationEndpoint = ""
var OidcTokenEndpoint = ""
var OidcUserinfoEndpoint = ""

var WeChatServerAddress = ""
var WeChatServerToken = ""
var WeChatAccountQRCodeImageURL = ""

// Wallet login
var AutoRegisterEnabled = false
var JWTSecret = ""
var JWTExpireHours = 72
var RefreshTokenExpireHours = 24 * 30
var NonceTTLMinutes = 10
var RefreshCookieDomain = ""
var RefreshCookieSecure = false
var RefreshCookieSameSite = "lax"

// Optional fallback secrets (comma-separated env JWT_FALLBACK_SECRETS) for verifying wallet JWTs issued by external services.
var JWTFallbackSecrets []string

// UCAN auth
var UcanAud = ""

const DefaultUcanResourcePrefix = "llm:"
const DefaultUcanAction = "invoke"

const AppCompatUcanResource = "app:*"
const AppCompatUcanAction = "invoke"
const AppScopedCompatUcanResource = "app:all:*"
const AppScopedCompatUcanAction = "invoke"
const CompatUcanResource = "router:llm"
const CompatUcanAction = "invoke"

// Compatibility alias for previously issued tokens.
const ProfileCompatUcanResource = "profile"
const ProfileCompatUcanAction = "read"

var UcanResource = ""
var UcanAction = DefaultUcanAction
var UcanTrustedIssuerDIDs []string

// CORS allowlist (comma-separated env CORS_ALLOWED_ORIGINS)
var CorsAllowedOrigins []string

var NotifyProvider = ""
var NotifyWebhookURL = ""
var NotifySecret = ""
var NotifyToken = ""

var TurnstileSiteKey = ""
var TurnstileSecretKey = ""

var NewUserRewardTopupPlanID = ""
var InviterRewardTopupPlanID = ""
var ChannelDisableThreshold = 5.0
var QuotaRemindThreshold int64 = 1000
var PreConsumedQuota int64 = 500
var RetryTimes = 0

var RootUserEmail = ""

var IsMasterNode = true

var Mode = RuntimeModeLegacy

func IsLegacyMode() bool {
	return Mode == RuntimeModeLegacy
}

func IsMigrationMode() bool {
	return Mode == RuntimeModeMigrate
}

func IsAPIMode() bool {
	return Mode == RuntimeModeAPI
}

func IsWorkerMode() bool {
	return Mode == RuntimeModeWorker
}

func RunsBackgroundWorkers() bool {
	return IsWorkerMode() || (IsLegacyMode() && IsMasterNode)
}

var RequestInterval = time.Duration(0)

var SyncFrequency = 10 * 60 // unit is second

var RelayTimeout = 0 // unit is second

var GeminiSafetySetting = "BLOCK_NONE"

// All duration's unit is seconds
var (
	GlobalApiRateLimitNum            = 480
	GlobalApiRateLimitDuration int64 = 3 * 60

	GlobalWebRateLimitNum            = 240
	GlobalWebRateLimitDuration int64 = 3 * 60

	UploadRateLimitNum            = 10
	UploadRateLimitDuration int64 = 60

	DownloadRateLimitNum            = 10
	DownloadRateLimitDuration int64 = 60

	CriticalRateLimitNum            = 20
	CriticalRateLimitDuration int64 = 20 * 60
)

var EnableMetric = false
var MetricQueueSize = 10
var MetricSuccessRateThreshold = 0.8
var MetricAutoRecoverAfterSeconds = 300

var RootWalletAddress = ""
var RootWalletAddresses []string

var GeminiVersion = "v1"

var OnlyOneLogFile = false
var LogRotateMaxSizeMB = 100
var LogRotateMaxBackups = 10
var LogRotateMaxAgeDays = 14
var LogRotateCompress = false

var RelayProxy = ""
var UserContentRequestProxy = ""
var UserContentRequestTimeout = 30
var UserContentRequestPrivateHostAllowlist = []string{}

var EnforceIncludeUsage = false
var TestPrompt = "Output only your specific model name with no additional text."
