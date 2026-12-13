package model

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/logger"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var DB *gorm.DB
var LOG_DB *gorm.DB

func CreateRootAccountIfNeed() error {
	logger.SysLog("skip default root account bootstrap; system-level user management now depends on bootstrap.root_wallet_address")
	return nil
}

func chooseDB(dsn string) (*gorm.DB, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, errors.New("database.sql_dsn is required and only PostgreSQL is supported")
	}
	return openPostgreSQL(trimmed, true)
}

func chooseMigrationDB(dsn string) (*gorm.DB, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, errors.New("database.sql_dsn is required and only PostgreSQL is supported")
	}
	return openPostgreSQL(trimmed, false)
}

func openPostgreSQL(dsn string, prepareStmt bool) (*gorm.DB, error) {
	if !isPostgreSQLDSN(dsn) {
		return nil, errors.New("unsupported database.sql_dsn: only PostgreSQL DSN is supported")
	}
	logger.SysLog("using PostgreSQL as database")
	common.UsingPostgreSQL = true
	return gorm.Open(postgres.New(postgres.Config{
		DSN:                  dsn,
		PreferSimpleProtocol: true, // disables implicit prepared statement usage
	}), &gorm.Config{
		PrepareStmt: prepareStmt,
	})
}

func isPostgreSQLDSN(dsn string) bool {
	normalized := strings.ToLower(strings.TrimSpace(dsn))
	if normalized == "" {
		return false
	}
	return strings.HasPrefix(normalized, "postgres://") ||
		strings.HasPrefix(normalized, "postgresql://") ||
		strings.Contains(normalized, "host=")
}

func InitDB() {
	var err error
	DB, err = chooseDB(common.SQLDSN)
	if err != nil {
		logger.FatalLog("failed to initialize database: " + err.Error())
		return
	}

	setDBConns(DB)

	if config.IsMigrationMode() {
		logger.SysLog("database migration started")
		if err = migrateDB(); err != nil {
			logger.FatalLog("failed to migrate database: " + err.Error())
			return
		}
		logger.SysLog("database migrated")
		return
	}

	if config.IsAPIMode() || config.IsWorkerMode() {
		if err = ensureVersionedMigrationsCurrent(DB, migrationScopeMain, mainVersionedMigrations()); err != nil {
			logger.FatalLog("database schema is not ready: " + err.Error())
			return
		}
		if config.IsWorkerMode() {
			if err := openSchedulerDB(common.SQLDSN); err != nil {
				logger.FatalLog("failed to connect scheduler to database: " + err.Error())
				return
			}
		}
		if err = SyncModelPricingCatalogWithDB(DB); err != nil {
			logger.SysError("failed to sync model pricing catalog: " + err.Error())
		}
		return
	}

	if !config.IsMasterNode {
		if err = SyncModelPricingCatalogWithDB(DB); err != nil {
			logger.SysError("failed to sync model pricing catalog: " + err.Error())
		}
		return
	}

	logger.SysLog("database migration started")
	if err = migrateDB(); err != nil {
		logger.FatalLog("failed to migrate database: " + err.Error())
		return
	}
	logger.SysLog("database migrated")
	if err := openSchedulerDB(common.SQLDSN); err != nil {
		logger.FatalLog("failed to connect scheduler to database: " + err.Error())
		return
	}
	if err = SyncModelPricingCatalogWithDB(DB); err != nil {
		logger.SysError("failed to sync model pricing catalog: " + err.Error())
	}
	rowsAffected, cleanupErr := CleanupDanglingGroupModelChannels()
	if cleanupErr != nil {
		logger.SysError("failed to cleanup dangling group model channels: " + cleanupErr.Error())
	} else if rowsAffected > 0 {
		logger.SysLogf("cleaned dangling group model channels: %d", rowsAffected)
	}
}

func migrateDB() error {
	migrationDB, err := chooseMigrationDB(common.SQLDSN)
	if err != nil {
		return err
	}
	setDBConns(migrationDB)
	defer func() {
		_ = closeDB(migrationDB)
	}()
	return runMainVersionedMigrations(migrationDB)
}

func InitLogDB() {
	if common.LogSQLDSN == "" {
		LOG_DB = DB
		if config.IsMigrationMode() {
			logger.SysLog("log database migration started")
			if err := migrateLOGDBWithDSN(common.SQLDSN); err != nil {
				logger.FatalLog("failed to migrate log database: " + err.Error())
				return
			}
			logger.SysLog("log database migrated")
			return
		}
		if config.IsAPIMode() || config.IsWorkerMode() {
			if err := ensureVersionedMigrationsCurrent(DB, migrationScopeLog, logVersionedMigrations()); err != nil {
				logger.FatalLog("log database schema is not ready: " + err.Error())
			}
			return
		}
		if !config.IsMasterNode {
			return
		}
		logger.SysLog("log database migration started")
		err := migrateLOGDBWithDSN(common.SQLDSN)
		if err != nil {
			logger.FatalLog("failed to migrate log database: " + err.Error())
			return
		}
		logger.SysLog("log database migrated")
		return
	}

	logger.SysLog("using secondary database for table event_logs")
	var err error
	LOG_DB, err = chooseDB(common.LogSQLDSN)
	if err != nil {
		logger.FatalLog("failed to initialize secondary database: " + err.Error())
		return
	}

	setDBConns(LOG_DB)

	if config.IsMigrationMode() {
		logger.SysLog("secondary database migration started")
		if err = migrateLOGDB(); err != nil {
			logger.FatalLog("failed to migrate secondary database: " + err.Error())
			return
		}
		logger.SysLog("secondary database migrated")
		return
	}
	if config.IsAPIMode() || config.IsWorkerMode() {
		if err = ensureVersionedMigrationsCurrent(LOG_DB, migrationScopeLog, logVersionedMigrations()); err != nil {
			logger.FatalLog("secondary database schema is not ready: " + err.Error())
		}
		return
	}

	if !config.IsMasterNode {
		return
	}

	logger.SysLog("secondary database migration started")
	err = migrateLOGDB()
	if err != nil {
		logger.FatalLog("failed to migrate secondary database: " + err.Error())
		return
	}
	logger.SysLog("secondary database migrated")
}

func migrateLOGDB() error {
	return migrateLOGDBWithDSN(common.LogSQLDSN)
}

func migrateLOGDBWithDSN(dsn string) error {
	migrationDB, err := chooseMigrationDB(dsn)
	if err != nil {
		return err
	}
	setDBConns(migrationDB)
	defer func() {
		_ = closeDB(migrationDB)
	}()
	return runLogVersionedMigrations(migrationDB)
}

func setDBConns(db *gorm.DB) *sql.DB {
	if config.DebugSQLEnabled {
		db = db.Debug()
	}

	sqlDB, err := db.DB()
	if err != nil {
		logger.FatalLog("failed to connect database: " + err.Error())
		return nil
	}

	sqlDB.SetMaxIdleConns(common.SQLMaxIdleConns)
	sqlDB.SetMaxOpenConns(common.SQLMaxOpenConns)
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.SQLMaxLifetimeSeconds))
	return sqlDB
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	if schedulerDB != nil {
		if err := closeDB(schedulerDB); err != nil {
			return err
		}
	}
	if LOG_DB != DB {
		err := closeDB(LOG_DB)
		if err != nil {
			return err
		}
	}
	return closeDB(DB)
}
