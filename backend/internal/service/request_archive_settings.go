package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Fork-only (LichKing-2234/sub2api): admin settings of the request archive.
//
// Stored under request_archive_config, edited on the admin backup page next to
// "Async image object storage". When the setting was never saved the defaults
// apply: archiving on, reuse the backup S3 credentials, prefix request-archive/,
// keep 90 days. Saving takes effect without a restart.

const (
	settingKeyRequestArchiveConfig     = "request_archive_config"
	defaultRequestArchivePrefix        = "request-archive/"
	defaultRequestArchiveRetentionDays = 90
	maxRequestArchiveRetentionDays     = 3650
)

// ErrRequestArchiveIncomplete means the archive is enabled but has no usable S3 target.
var ErrRequestArchiveIncomplete = errors.New("request archive is enabled but bucket/access_key_id/secret_access_key are incomplete")

// RequestArchiveSettings is the admin-editable request archive configuration.
//
// ReuseBackupS3 borrows the endpoint and keys of the database backup S3 settings and
// only uses its own Bucket/Prefix, so "backups/ for data, request-archive/ for
// requests" needs no duplicated credentials.
type RequestArchiveSettings struct {
	Enabled       bool   `json:"enabled"`
	ReuseBackupS3 bool   `json:"reuse_backup_s3"`
	Bucket        string `json:"bucket"` // empty + reuse: the backup bucket
	Prefix        string `json:"prefix"`
	// RetentionDays removes archived objects older than this many days; 0 keeps them.
	RetentionDays int `json:"retention_days"`

	// Only used when ReuseBackupS3 is false.
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key,omitempty"` //nolint:revive // field name follows AWS convention
	ForcePathStyle  bool   `json:"force_path_style"`
}

// DefaultRequestArchiveSettings is what applies before the admin saves anything.
func DefaultRequestArchiveSettings() RequestArchiveSettings {
	return RequestArchiveSettings{
		Enabled:       true,
		ReuseBackupS3: true,
		Prefix:        defaultRequestArchivePrefix,
		RetentionDays: defaultRequestArchiveRetentionDays,
		Region:        "auto",
	}
}

func normalizeRequestArchiveSettings(in *RequestArchiveSettings) {
	in.Bucket = strings.TrimSpace(in.Bucket)
	in.Endpoint = strings.TrimSpace(in.Endpoint)
	in.Region = strings.TrimSpace(in.Region)
	in.AccessKeyID = strings.TrimSpace(in.AccessKeyID)
	in.SecretAccessKey = strings.TrimSpace(in.SecretAccessKey)

	in.Prefix = strings.TrimLeft(strings.TrimSpace(in.Prefix), "/")
	if in.Prefix == "" {
		in.Prefix = defaultRequestArchivePrefix
	}
	if !strings.HasSuffix(in.Prefix, "/") {
		in.Prefix += "/"
	}
	if in.Region == "" {
		in.Region = "auto"
	}
	if in.RetentionDays < 0 {
		in.RetentionDays = 0
	}
	if in.RetentionDays > maxRequestArchiveRetentionDays {
		in.RetentionDays = maxRequestArchiveRetentionDays
	}
}

// GetSettings returns the settings with the secret removed (defaults if never saved).
func (s *RequestArchiveService) GetSettings(ctx context.Context) (*RequestArchiveSettings, error) {
	settings, err := s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		defaults := DefaultRequestArchiveSettings()
		settings = &defaults
	}
	settings.SecretAccessKey = ""
	return settings, nil
}

// SecretConfigured tells the UI whether a secret is already stored (or inherited).
func (s *RequestArchiveService) SecretConfigured(ctx context.Context) bool {
	settings, err := s.loadSettings(ctx)
	if err != nil {
		return false
	}
	if settings == nil || settings.ReuseBackupS3 {
		cfg, err := s.backupCredentials(ctx)
		return err == nil && cfg != nil && cfg.SecretAccessKey != ""
	}
	return settings.SecretAccessKey != ""
}

// UpdateSettings saves the settings and applies them immediately. An empty
// SecretAccessKey keeps the stored one.
func (s *RequestArchiveService) UpdateSettings(ctx context.Context, in RequestArchiveSettings) (*RequestArchiveSettings, error) {
	normalizeRequestArchiveSettings(&in)

	if in.ReuseBackupS3 {
		// Reusing the backup credentials stores no key of its own.
		in.Endpoint, in.Region, in.AccessKeyID, in.SecretAccessKey = "", "", "", ""
		in.ForcePathStyle = false
	} else if in.SecretAccessKey == "" {
		if old, err := s.loadSettings(ctx); err == nil && old != nil {
			in.SecretAccessKey = old.SecretAccessKey
		}
	} else {
		// Same rule as the backup and image storage settings: never encrypt with an
		// ephemeral key, the ciphertext would be unreadable after a restart.
		if s.backup == nil || !s.backup.EncryptionKeyConfigured() {
			return nil, ErrSecretEncryptionKeyNotConfigured
		}
		encrypted, err := s.encryptor.Encrypt(in.SecretAccessKey)
		if err != nil {
			return nil, fmt.Errorf("encrypt secret: %w", err)
		}
		in.SecretAccessKey = encrypted
	}

	data, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal request archive settings: %w", err)
	}
	if s.settingRepo == nil {
		return nil, errors.New("setting repository is unavailable")
	}
	if err := s.settingRepo.Set(ctx, settingKeyRequestArchiveConfig, string(data)); err != nil {
		return nil, fmt.Errorf("save request archive settings: %w", err)
	}
	s.Refresh(ctx)

	in.SecretAccessKey = ""
	return &in, nil
}

// TestConnection builds a client from the given settings and checks the bucket.
// An empty SecretAccessKey falls back to the stored value, like UpdateSettings.
func (s *RequestArchiveService) TestConnection(ctx context.Context, in RequestArchiveSettings) error {
	normalizeRequestArchiveSettings(&in)
	if !in.ReuseBackupS3 && in.SecretAccessKey == "" {
		if old, err := s.loadSettings(ctx); err == nil && old != nil {
			in.SecretAccessKey = old.SecretAccessKey
		}
	}
	cfg, err := s.toS3Config(ctx, &in)
	if err != nil {
		return err
	}
	if !cfg.IsConfigured() {
		return ErrRequestArchiveIncomplete
	}
	if s.factory == nil {
		return errors.New("request archive storage factory is unavailable")
	}
	store, err := s.factory(ctx, cfg)
	if err != nil {
		return err
	}
	return store.HeadBucket(ctx)
}

// effectiveSettings returns the stored settings or the defaults.
func (s *RequestArchiveService) effectiveSettings(ctx context.Context) (*RequestArchiveSettings, error) {
	settings, err := s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		defaults := DefaultRequestArchiveSettings()
		return &defaults, nil
	}
	normalizeRequestArchiveSettings(settings)
	return settings, nil
}

// toS3Config resolves the S3 connection the archive writes to (secret decrypted).
func (s *RequestArchiveService) toS3Config(ctx context.Context, in *RequestArchiveSettings) (*BackupS3Config, error) {
	cfg := &BackupS3Config{
		Endpoint:        in.Endpoint,
		Region:          in.Region,
		Bucket:          in.Bucket,
		AccessKeyID:     in.AccessKeyID,
		SecretAccessKey: in.SecretAccessKey,
		Prefix:          in.Prefix,
		ForcePathStyle:  in.ForcePathStyle,
	}
	if in.ReuseBackupS3 {
		backupCfg, err := s.backupCredentials(ctx)
		if err != nil {
			return nil, err
		}
		if backupCfg == nil {
			return nil, errors.New("request archive is set to reuse the backup S3 configuration, but no backup S3 configuration exists")
		}
		cfg.Endpoint = backupCfg.Endpoint
		cfg.Region = backupCfg.Region
		cfg.AccessKeyID = backupCfg.AccessKeyID
		cfg.SecretAccessKey = backupCfg.SecretAccessKey
		cfg.ForcePathStyle = backupCfg.ForcePathStyle
		if cfg.Bucket == "" {
			cfg.Bucket = backupCfg.Bucket
		}
		return cfg, nil
	}
	if cfg.SecretAccessKey != "" && s.encryptor != nil {
		if decrypted, err := s.encryptor.Decrypt(cfg.SecretAccessKey); err == nil {
			cfg.SecretAccessKey = decrypted
		}
	}
	return cfg, nil
}

func (s *RequestArchiveService) backupCredentials(ctx context.Context) (*BackupS3Config, error) {
	if s.backup == nil {
		return nil, errors.New("backup service is unavailable")
	}
	return s.backup.loadS3Config(ctx)
}

// loadSettings reads the stored settings; nil means never saved.
func (s *RequestArchiveService) loadSettings(ctx context.Context) (*RequestArchiveSettings, error) {
	if s.settingRepo == nil {
		return nil, nil //nolint:nilnil // no repository means no stored settings
	}
	raw, err := s.settingRepo.GetValue(ctx, settingKeyRequestArchiveConfig)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, nil //nolint:nilnil // never configured is a valid state
	}
	var settings RequestArchiveSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return nil, fmt.Errorf("parse request archive settings: %w", err)
	}
	return &settings, nil
}
