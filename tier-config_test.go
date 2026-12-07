//
// Copyright (c) 2015-2024 MinIO, Inc.
//
// This file is part of MinIO Object Storage stack
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as
// published by the Free Software Foundation, either version 3 of the
// License, or (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <http://www.gnu.org/licenses/>.
//

package madmin

import (
	"encoding/json"
	"testing"
)

// TestUnmarshalInvalidTierConfig tests that TierConfig parsing can catch invalid tier configs
func TestUnmarshalInvalidTierConfig(t *testing.T) {
	testCases := []struct {
		cfg TierConfig
		err error
	}{
		{
			cfg: TierConfig{
				Version: TierConfigVer,
				Name:    "S3TIER?",
				Type:    S3,
				GCS: &TierGCS{
					Creds:        "VWJ1bnR1IDIwLjA0LjEgTFRTIFxuIFxsCgo",
					Bucket:       "ilmtesting",
					Endpoint:     "https://storage.googleapis.com/",
					Prefix:       "testprefix",
					Region:       "us-west-2",
					StorageClass: "",
				},
			},
			err: ErrTierInvalidConfig,
		},
		{
			cfg: TierConfig{
				Version: "invalid-version",
				Name:    "INVALIDTIER",
				Type:    GCS,
				GCS: &TierGCS{
					Creds:        "VWJ1bnR1IDIwLjA0LjEgTFRTIFxuIFxsCgo",
					Bucket:       "ilmtesting",
					Endpoint:     "https://storage.googleapis.com/",
					Prefix:       "testprefix",
					Region:       "us-west-2",
					StorageClass: "",
				},
			},
			err: ErrTierInvalidConfigVersion,
		},
		{
			cfg: TierConfig{
				Version: TierConfigVer,
				Type:    GCS,
				GCS: &TierGCS{
					Creds:        "VWJ1bnR1IDIwLjA0LjEgTFRTIFxuIFxsCgo",
					Bucket:       "ilmtesting",
					Endpoint:     "https://storage.googleapis.com/",
					Prefix:       "testprefix",
					Region:       "us-west-2",
					StorageClass: "",
				},
			},
			err: ErrTierNameEmpty,
		},
		{
			cfg: TierConfig{
				Version: TierConfigVer,
				Name:    "GCSTIER",
				Type:    GCS,
				GCS: &TierGCS{
					Creds:        "VWJ1bnR1IDIwLjA0LjEgTFRTIFxuIFxsCgo",
					Bucket:       "ilmtesting",
					Endpoint:     "https://storage.googleapis.com/",
					Prefix:       "testprefix",
					Region:       "us-west-2",
					StorageClass: "",
				},
			},
			err: nil,
		},
	}
	for i, tc := range testCases {
		data, err := json.Marshal(tc.cfg)
		if err != nil {
			t.Fatalf("Test %d: Failed to marshal tier config %v: %v", i+1, tc.cfg, err)
		}
		var cfg TierConfig
		err = json.Unmarshal(data, &cfg)
		if err != tc.err {
			t.Fatalf("Test %d: Failed in unmarshal tier config %s: expected %v got %v", i+1, data, tc.err, err)
		}
	}

	// Test invalid tier type
	evilJSON := []byte(`{
                             "Version": "v1",
                             "Type" : "not-a-type",
                             "Name" : "GCSTIER3",
                             "GCS" : {
                               "Bucket" : "ilmtesting",
                               "Prefix" : "testprefix3",
                               "Endpoint" : "https://storage.googleapis.com/",
                               "Creds": "VWJ1bnR1IDIwLjA0LjEgTFRTIFxuIFxsCgo",
                               "Region" : "us-west-2",
                               "StorageClass" : ""
                             }
                            }`)
	var cfg TierConfig
	err := json.Unmarshal(evilJSON, &cfg)
	if err != ErrTierTypeUnsupported {
		t.Fatalf("Expected to fail with unsupported type but got %v", err)
	}
}

func TestTierConfigEqual(t *testing.T) {
	base := func() TierConfig {
		return TierConfig{
			Version: TierConfigVer,
			Type:    S3,
			Name:    "WARM",
			S3:      &TierS3{Endpoint: "https://s3.example.com", AccessKey: "access", SecretKey: "secret", Bucket: "warm"},
			Azure:   &TierAzure{AccountKey: "key", SPAuth: ServicePrincipalAuth{ClientSecret: "sp-secret"}},
			GCS:     &TierGCS{Creds: "creds"},
			MinIO:   &TierMinIO{SecretKey: "minio-secret"},
		}
	}

	testCases := []struct {
		name   string
		change func(*TierConfig)
		equal  bool
	}{
		{name: "identical copies", change: func(*TierConfig) {}, equal: true},
		{name: "version", change: func(c *TierConfig) { c.Version = "v2" }},
		{name: "type", change: func(c *TierConfig) { c.Type = MinIO }},
		{name: "name", change: func(c *TierConfig) { c.Name = "COLD" }},
		{name: "s3 field", change: func(c *TierConfig) { c.S3.SecretKey = "rotated" }},
		{name: "azure nested field", change: func(c *TierConfig) { c.Azure.SPAuth.ClientSecret = "rotated" }},
		{name: "gcs field", change: func(c *TierConfig) { c.GCS.Creds = "rotated" }},
		{name: "minio field", change: func(c *TierConfig) { c.MinIO.SecretKey = "rotated" }},
		{name: "nil backend", change: func(c *TierConfig) { c.S3 = nil }},
		{name: "zero backend", change: func(c *TierConfig) { c.S3 = &TierS3{} }},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := base(), base()
			tc.change(&b)
			if got := a.Equal(b); got != tc.equal {
				t.Fatalf("a.Equal(b) = %v, want %v", got, tc.equal)
			}
			if got := b.Equal(a); got != tc.equal {
				t.Fatalf("b.Equal(a) = %v, want %v", got, tc.equal)
			}
		})
	}

	var empty TierConfig
	if !empty.Equal(TierConfig{}) {
		t.Fatal("zero values should be equal")
	}

	zeroS3 := TierConfig{S3: &TierS3{}}
	if empty.Equal(zeroS3) || zeroS3.Equal(empty) {
		t.Fatal("a nil backend should not equal a zero-value backend")
	}
}

func TestTierConfigCloneRedactsSecrets(t *testing.T) {
	const secret = "top-secret"

	testCases := []struct {
		name string
		cfg  TierConfig
		leak func(TierConfig) string
	}{
		{
			name: "s3",
			cfg:  TierConfig{Type: S3, Name: "S3TIER", S3: &TierS3{AccessKey: "ak", SecretKey: secret}},
			leak: func(c TierConfig) string { return c.S3.SecretKey },
		},
		{
			name: "azure account key",
			cfg:  TierConfig{Type: Azure, Name: "AZTIER", Azure: &TierAzure{AccountName: "acct", AccountKey: secret}},
			leak: func(c TierConfig) string { return c.Azure.AccountKey },
		},
		{
			name: "azure service principal",
			cfg: TierConfig{Type: Azure, Name: "AZSPTIER", Azure: &TierAzure{
				AccountName: "acct",
				SPAuth:      ServicePrincipalAuth{TenantID: "tenant", ClientID: "client", ClientSecret: secret},
			}},
			leak: func(c TierConfig) string { return c.Azure.SPAuth.ClientSecret },
		},
		{
			name: "gcs",
			cfg:  TierConfig{Type: GCS, Name: "GCSTIER", GCS: &TierGCS{Creds: secret}},
			leak: func(c TierConfig) string { return c.GCS.Creds },
		},
		{
			name: "minio",
			cfg:  TierConfig{Type: MinIO, Name: "MINIOTIER", MinIO: &TierMinIO{AccessKey: "ak", SecretKey: secret}},
			leak: func(c TierConfig) string { return c.MinIO.SecretKey },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cloned := tc.cfg.Clone()

			if got := tc.leak(cloned); got != "REDACTED" {
				t.Errorf("secret in clone = %q, want REDACTED", got)
			}
			if got := tc.leak(tc.cfg); got != secret {
				t.Errorf("Clone changed the original: secret = %q, want %q", got, secret)
			}
		})
	}
}

func TestTierConfigCloneKeepsServicePrincipalIdentity(t *testing.T) {
	cfg := TierConfig{Type: Azure, Name: "AZSPTIER", Azure: &TierAzure{
		SPAuth: ServicePrincipalAuth{TenantID: "tenant", ClientID: "client", ClientSecret: "secret"},
	}}

	sp := cfg.Clone().Azure.SPAuth
	if sp.TenantID != "tenant" || sp.ClientID != "client" {
		t.Errorf("Clone dropped the service principal identity: %+v", sp)
	}
}

func TestTierConfigCloneLeavesEmptyServicePrincipalEmpty(t *testing.T) {
	cfg := TierConfig{Type: Azure, Name: "AZTIER", Azure: &TierAzure{AccountName: "acct", AccountKey: "key"}}

	if sp := cfg.Clone().Azure.SPAuth; sp != (ServicePrincipalAuth{}) {
		t.Errorf("account key tier gained service principal fields: %+v", sp)
	}
}
