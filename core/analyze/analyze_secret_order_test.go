// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package analyze

import (
	"strings"
	"testing"
)

// Credential-bearing variables that also carry an object-storage prefix must be
// surfaced as secret names, so the operator is asked to fill them in. The
// object-storage prefix describes where the value points, not that the value is
// public. Only a bare bucket name (S3_BUCKET) is non-secret.
func TestClassifyEnvCredentialPrefixBeatsObjectStorage(t *testing.T) {
	cases := map[string]envClass{
		"S3_SECRET_ACCESS_KEY":    classStorageSecret,
		"S3_API_KEY":              classStorageSecret,
		"GCS_SERVICE_ACCOUNT_KEY": classStorageSecret,
		"BLOB_READ_WRITE_TOKEN":   classStorageSecret,
		"S3_BUCKET":               classObjectStorage,
		"GCS_BUCKET_NAME":         classObjectStorage,
	}
	for name, want := range cases {
		if got, _ := classifyEnv(name); got != want {
			t.Errorf("classifyEnv(%q) = %v, want %v", name, got, want)
		}
	}
}

// End-to-end: a credential read from source must land in Profile.Secrets even
// when its name carries an object-storage prefix, while a bare bucket variable
// still produces the object-storage need without being treated as a secret.
func TestObjectStorageCredentialSurfacesAsSecretName(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "settings.py", strings.Join([]string{
		`bucket = os.getenv("S3_BUCKET")`,
		`key = os.getenv("S3_SECRET_ACCESS_KEY")`,
	}, "\n"))

	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}

	secrets := map[string]bool{}
	for _, s := range res.Profile.Secrets {
		secrets[s.Name] = true
	}
	if !secrets["S3_SECRET_ACCESS_KEY"] {
		t.Errorf("S3_SECRET_ACCESS_KEY must surface as a secret name, got %v", res.Profile.Secrets)
	}
	if secrets["S3_BUCKET"] {
		t.Errorf("a bare bucket name must not be a secret, got %v", res.Profile.Secrets)
	}

	foundStorage := false
	for _, n := range res.Profile.Needs {
		if n.Capability == "object-storage" {
			foundStorage = true
		}
	}
	if !foundStorage {
		t.Error("S3_BUCKET must still surface as an object-storage need")
	}
}

func TestStorageCredentialAlonePreservesNeed(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "settings.py", "token = os.getenv(\"BLOB_READ_WRITE_TOKEN\")\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := res.Profile.Secrets; len(s) != 1 || s[0].Name != "BLOB_READ_WRITE_TOKEN" {
		t.Fatalf("unexpected secrets: %v", s)
	}
	for _, need := range res.Profile.Needs {
		if need.Capability == "object-storage" {
			return
		}
	}
	t.Fatal("storage credential alone should still identify object storage")
}
