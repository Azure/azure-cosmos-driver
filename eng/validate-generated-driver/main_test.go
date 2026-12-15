// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License.

package main

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateIntegrity(t *testing.T) {
	root := writeFixture(t)
	if err := validateIntegrity(root, io.Discard); err != nil {
		t.Fatalf("validateIntegrity() error = %v", err)
	}
}

func TestValidateIntegrityGeneratedTargetMatrix(t *testing.T) {
	root := writeMatrixFixture(t)
	if err := validateIntegrity(root, io.Discard); err != nil {
		t.Fatalf("validateIntegrity() error = %v", err)
	}
}

func TestValidateIntegrityRejectsLegacySchema(t *testing.T) {
	root := writeFixture(t)
	manifest := readTestProvenance(t, root)
	manifest.SchemaVersion = 1
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)

	err := validateIntegrity(root, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "unsupported provenance schema_version 1") {
		t.Fatalf("validateIntegrity() error = %v, want schema 1 rejection", err)
	}
}

func TestValidateIntegrityRejectsInvalidSchemaTwoLayout(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*testing.T, string)
		want   string
	}{
		{
			name: "missing static library path",
			mutate: func(t *testing.T, root string) {
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].StaticLibraryPath = ""
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "static_library_path is",
		},
		{
			name: "legacy static library path",
			mutate: func(t *testing.T, root string) {
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].StaticLibraryPath = "linux/amd64/native/libazurecosmosdriver.a"
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "static_library_path is",
		},
		{
			name: "stale native directory",
			mutate: func(t *testing.T, root string) {
				if err := os.MkdirAll(filepath.Join(root, "linux", "amd64", "native"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: "removed native directory",
		},
		{
			name: "stale syso output",
			mutate: func(t *testing.T, root string) {
				writeTestFile(t, filepath.Join(root, "linux", "amd64", "driver.syso"), "stale")
			},
			want: "unexpected file under generated platform roots",
		},
		{
			name: "legacy linker search path",
			mutate: func(t *testing.T, root string) {
				filename := filepath.Join(root, "linux", "amd64", "link_linux_amd64.go")
				contents, err := os.ReadFile(filename)
				if err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filename, strings.ReplaceAll(string(contents), "-L${SRCDIR}", "-L${SRCDIR}/native"))
			},
			want: "unexpected source-relative library search path",
		},
		{
			name: "incorrect linker search path",
			mutate: func(t *testing.T, root string) {
				filename := filepath.Join(root, "linux", "amd64", "link_linux_amd64.go")
				contents, err := os.ReadFile(filename)
				if err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, filename, strings.ReplaceAll(string(contents), "-L${SRCDIR}", "-L${SRCDIR}/bogus"))
			},
			want: "unexpected source-relative library search path",
		},
		{
			name: "target toolchain mismatch",
			mutate: func(t *testing.T, root string) {
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].Toolchain.Target = "aarch64-unknown-linux-gnu"
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "does not match target triple",
		},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			root := writeFixture(t)
			test.mutate(t, root)
			err := validateIntegrity(root, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validateIntegrity() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestValidateIntegrityAgainstBaseAllowsSchemaOneToSchemaTwoMigration(t *testing.T) {
	root := writeMatrixFixture(t)
	current := readTestProvenance(t, root)
	contents, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	var base map[string]any
	if err := json.Unmarshal(contents, &base); err != nil {
		t.Fatal(err)
	}
	base["schema_version"] = float64(1)
	delete(base, "rust_toolchain")
	for _, target := range base["targets"].([]any) {
		target := target.(map[string]any)
		delete(target, "static_library_path")
		delete(target, "toolchain")
	}
	writeTestJSON(t, filepath.Join(root, "provenance.json"), base)
	commitFixture(t, root)
	writeTestJSON(t, filepath.Join(root, "provenance.json"), current)

	if err := validateIntegrityAgainstBase(root, "HEAD", io.Discard); err != nil {
		t.Fatalf("validateIntegrityAgainstBase() migration error = %v", err)
	}
}

func TestValidateIntegrityRejectsTamperedArchive(t *testing.T) {
	root := writeFixture(t)
	writeTestFile(t, filepath.Join(root, "linux", "amd64", "libazurecosmosdriver.a"), "tampered")
	err := validateIntegrity(root, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("validateIntegrity() error = %v, want SHA256 mismatch", err)
	}
}

func TestValidateIntegrityRejectsDuplicateModule(t *testing.T) {
	root := writeFixture(t)
	manifest := readTestProvenance(t, root)
	duplicate := manifest.Targets[0]
	duplicate.ID = "other-id"
	duplicate.Triple = "other-triple"
	manifest.Targets = append(manifest.Targets, duplicate)
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
	err := validateIntegrity(root, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "duplicate module path") {
		t.Fatalf("validateIntegrity() error = %v, want duplicate module path", err)
	}
}

func TestValidateIntegrityRejectsUnsafeModulePath(t *testing.T) {
	root := writeFixture(t)
	manifest := readTestProvenance(t, root)
	manifest.Targets[0].ModulePath = "../outside"
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
	err := validateIntegrity(root, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "unsafe module_path") {
		t.Fatalf("validateIntegrity() error = %v, want unsafe module_path", err)
	}
}

func TestValidateIntegrityRejectsUndeclaredNestedModule(t *testing.T) {
	root := writeFixture(t)
	writeTestFile(t, filepath.Join(root, "darwin", "arm64", "go.mod"), "module github.com/Azure/azure-cosmos-driver/darwin/arm64\n\ngo 1.25.0\n")
	err := validateIntegrity(root, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "missing from provenance.json") {
		t.Fatalf("validateIntegrity() error = %v, want missing provenance target", err)
	}
}

func TestValidateIntegrityRejectsUnexpectedGeneratedFile(t *testing.T) {
	root := writeFixture(t)
	writeTestFile(t, filepath.Join(root, "linux", "amd64", "README.md"), "unexpected")
	err := validateIntegrity(root, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "unexpected file under generated platform roots") {
		t.Fatalf("validateIntegrity() error = %v, want unexpected generated file", err)
	}
}

func TestValidateIntegrityAgainstBaseRejectsReleaseDeletion(t *testing.T) {
	root := writeFixture(t)
	commitFixture(t, root)
	if err := validateIntegrityAgainstBase(root, "HEAD", io.Discard); err != nil {
		t.Fatalf("validateIntegrityAgainstBase() before deletion error = %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "linux")); err != nil {
		t.Fatal(err)
	}
	for _, filename := range []string{"provenance.json", "SHA256SUMS"} {
		if err := os.Remove(filepath.Join(root, filename)); err != nil {
			t.Fatal(err)
		}
	}
	err := validateIntegrityAgainstBase(root, "HEAD", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "generated release cannot be deleted") {
		t.Fatalf("validateIntegrityAgainstBase() error = %v, want release deletion failure", err)
	}
}

func TestValidateIntegrityAgainstBaseRejectsPublishedTargetRemoval(t *testing.T) {
	root := writeMatrixFixture(t)
	commitFixture(t, root)
	base := readTestProvenance(t, root)
	removed := base.Targets[len(base.Targets)-1]
	current := base
	current.Targets = append([]provenanceTarget(nil), base.Targets[:len(base.Targets)-1]...)
	writeTestJSON(t, filepath.Join(root, "provenance.json"), current)
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(removed.ModulePath))); err != nil {
		t.Fatal(err)
	}
	var checksums strings.Builder
	for _, target := range current.Targets {
		fmt.Fprintf(&checksums, "%s  %s\n", target.StaticLibrarySHA256, target.StaticLibraryPath)
	}
	writeTestFile(t, filepath.Join(root, "SHA256SUMS"), checksums.String())

	err := validateIntegrityAgainstBase(root, "HEAD", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "previously published target") {
		t.Fatalf("validateIntegrityAgainstBase() error = %v, want published target removal failure", err)
	}
}

func TestValidateIntegrityAcceptsBoundNotice(t *testing.T) {
	root := writeFixture(t)
	bindTestNotice(t, root, "Third-party notices\n")
	if err := validateIntegrity(root, io.Discard); err != nil {
		t.Fatalf("validateIntegrity() error = %v", err)
	}
}

func TestValidateIntegrityRejectsInvalidNotice(t *testing.T) {
	noticePath := func(root string) string { return filepath.Join(root, "linux", "amd64", noticeFile) }
	for _, test := range []struct {
		name   string
		mutate func(*testing.T, string)
		want   string
	}{
		{
			name: "unbound notice under schema 2",
			mutate: func(t *testing.T, root string) {
				writeTestFile(t, noticePath(root), "Third-party notices\n")
			},
			want: "unexpected file under generated platform roots",
		},
		{
			name: "notice hash under schema 2",
			mutate: func(t *testing.T, root string) {
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].NoticeSHA256 = testHash("Third-party notices\n")
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "requires provenance schema_version 3",
		},
		{
			name: "schema 3 without evidence",
			mutate: func(t *testing.T, root string) {
				bindTestNotice(t, root, "Third-party notices\n")
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].NoticeSHA256 = ""
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "binds no module evidence",
		},
		{
			name: "missing notice",
			mutate: func(t *testing.T, root string) {
				bindTestNotice(t, root, "Third-party notices\n")
				if err := os.Remove(noticePath(root)); err != nil {
					t.Fatal(err)
				}
			},
			want: `required file "linux/amd64/NOTICE.txt"`,
		},
		{
			name: "tampered notice",
			mutate: func(t *testing.T, root string) {
				bindTestNotice(t, root, "Third-party notices\n")
				writeTestFile(t, noticePath(root), "edited after release\n")
			},
			want: "NOTICE.txt SHA256 mismatch",
		},
		{
			name: "empty notice",
			mutate: func(t *testing.T, root string) {
				bindTestNotice(t, root, "\n")
			},
			want: "must not be empty",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := writeFixture(t)
			test.mutate(t, root)
			err := validateIntegrity(root, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validateIntegrity() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestValidateIntegrityAgainstBaseRejectsDroppedEvidence(t *testing.T) {
	for _, test := range []struct {
		name   string
		bind   func(*testing.T, string)
		remove []string
		clear  func(*provenanceTarget)
		want   string
	}{
		{
			name:   "notice",
			bind:   func(t *testing.T, root string) { bindTestNotice(t, root, "Third-party notices\n") },
			remove: []string{noticeFile},
			clear:  func(target *provenanceTarget) { target.NoticeSHA256 = "" },
			want:   "cannot drop its NOTICE.txt",
		},
		{
			name:   "SBOMs",
			bind:   bindDefaultTestSBOMs,
			remove: []string{sbomFile, sbom3File, componentSBOMFile},
			clear: func(target *provenanceTarget) {
				target.SBOMSHA256 = ""
				target.SBOMSPDX3SHA256 = ""
				target.ComponentSBOMSHA256 = ""
			},
			want: "cannot drop its sbom.spdx.json",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := writeFixture(t)
			test.bind(t, root)
			commitFixture(t, root)

			manifest := readTestProvenance(t, root)
			manifest.SchemaVersion = 2
			test.clear(&manifest.Targets[0])
			writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			for _, name := range test.remove {
				if err := os.Remove(filepath.Join(root, "linux", "amd64", name)); err != nil {
					t.Fatal(err)
				}
			}

			err := validateIntegrityAgainstBase(root, "HEAD", io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validateIntegrityAgainstBase() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestValidateIntegrityAcceptsBoundSBOMs(t *testing.T) {
	root := writeFixture(t)
	bindTestNotice(t, root, "Third-party notices\n")
	bindDefaultTestSBOMs(t, root)
	if err := validateIntegrity(root, io.Discard); err != nil {
		t.Fatalf("validateIntegrity() error = %v", err)
	}
}

func TestValidateIntegrityRejectsInvalidSBOM(t *testing.T) {
	sbomPath := func(root string) string { return filepath.Join(root, "linux", "amd64", sbomFile) }
	archiveHash := testHash("representative-static-archive")
	for _, test := range []struct {
		name   string
		mutate func(*testing.T, string)
		want   string
	}{
		{
			name: "unbound SBOM under schema 2",
			mutate: func(t *testing.T, root string) {
				writeTestFile(t, sbomPath(root), testSPDX22(archiveHash))
			},
			want: "unexpected file under generated platform roots",
		},
		{
			name: "SBOM hash under schema 2",
			mutate: func(t *testing.T, root string) {
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].SBOMSHA256 = testHash(testSPDX22(archiveHash))
				manifest.Targets[0].SBOMSPDX3SHA256 = testHash(testSPDX3(archiveHash))
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "requires provenance schema_version 3",
		},
		{
			name: "missing SPDX 3.0 binding",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].SBOMSPDX3SHA256 = ""
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "must bind all three SBOMs",
		},
		{
			name: "only the 1ES SBOMs bound",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				if err := os.Remove(filepath.Join(root, "linux", "amd64", componentSBOMFile)); err != nil {
					t.Fatal(err)
				}
				manifest := readTestProvenance(t, root)
				manifest.Targets[0].ComponentSBOMSHA256 = ""
				writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
			},
			want: "must bind all three SBOMs",
		},
		{
			name: "only the component SBOM bound",
			mutate: func(t *testing.T, root string) {
				bindTestComponentSBOM(t, root, testComponentSPDX(archiveHash, "MIT"))
			},
			want: "must bind all three SBOMs",
		},
		{
			name: "tampered component SBOM",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				writeTestFile(t, filepath.Join(root, "linux", "amd64", componentSBOMFile), testComponentSPDX(archiveHash, "MIT"))
			},
			want: "libazurecosmosdriver.spdx.json SHA256 mismatch",
		},
		{
			name: "tampered SBOM",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				writeTestFile(t, sbomPath(root), strings.Replace(testSPDX22(archiveHash), "/test/1", "/test/edited", 1))
			},
			want: "sbom.spdx.json SHA256 mismatch",
		},
		{
			name: "SPDX 2.2 SBOM for another archive",
			mutate: func(t *testing.T, root string) {
				bindTestSBOMs(t, root, testSPDX22(testHash("other-archive")), testSPDX3(archiveHash))
			},
			want: "sbom.spdx.json: does not describe ./libazurecosmosdriver.a",
		},
		{
			name: "SPDX 3 SBOM for another archive",
			mutate: func(t *testing.T, root string) {
				bindTestSBOMs(t, root, testSPDX22(archiveHash), testSPDX3(testHash("other-archive")))
			},
			want: "sbom.spdx3.json: does not describe ./libazurecosmosdriver.a",
		},
		{
			name: "not an SPDX document",
			mutate: func(t *testing.T, root string) {
				bindTestSBOMs(t, root, `{"name":"not spdx"}`+"\n", testSPDX3(archiveHash))
			},
			want: "is not an SPDX 2.2 document",
		},
		{
			name: "root SBOM references an unpublished document",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				writeTestRootSBOM(t, root, testSPDX22(archiveHash), testSPDX3(archiveHash), "unpublished per-target SBOM")
			},
			want: "which no module publishes",
		},
		{
			name: "missing root SBOM",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				if err := os.Remove(filepath.Join(root, filepath.FromSlash(rootSBOMPath))); err != nil {
					t.Fatal(err)
				}
			},
			want: "root SBOM _manifest/spdx_2.2/manifest.spdx.json",
		},
		{
			name: "component SBOM for another archive",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				bindTestComponentSBOM(t, root, testComponentSPDX(testHash("other-archive"), "MIT"))
			},
			want: "libazurecosmosdriver.spdx.json: does not describe ./libazurecosmosdriver.a",
		},
		{
			name: "component SBOM package without a declared license",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				bindTestComponentSBOM(t, root, testComponentSPDX(archiveHash, "NOASSERTION"))
			},
			want: "package alpha 1.0.0 declares no license",
		},
		{
			name: "component SBOM in another SPDX version",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				bindTestComponentSBOM(t, root, strings.Replace(testComponentSPDX(archiveHash, "MIT"), "SPDX-2.3", "SPDX-2.2", 1))
			},
			want: "is not an SPDX 2.3 document",
		},
		{
			name: "component SBOM does not describe the archive",
			mutate: func(t *testing.T, root string) {
				bindDefaultTestSBOMs(t, root)
				bindTestComponentSBOM(t, root, strings.Replace(testComponentSPDX(archiveHash, "MIT"), "DESCRIBES", "CONTAINS", 1))
			},
			want: "libazurecosmosdriver.spdx.json: does not describe ./libazurecosmosdriver.a",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := writeFixture(t)
			test.mutate(t, root)
			err := validateIntegrity(root, io.Discard)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validateIntegrity() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestValidateIntegrityRejectsInconsistentTargetEvidence(t *testing.T) {
	root := writeMatrixFixture(t)
	manifest := readTestProvenance(t, root)
	manifest.SchemaVersion = evidenceSchemaVersion
	manifest.Targets[0].NoticeSHA256 = testHash("notice")
	manifest.Targets[1].NoticeSHA256 = testHash("notice")
	manifest.Targets[1].SBOMSHA256 = testHash("sbom")
	manifest.Targets[1].SBOMSPDX3SHA256 = testHash("sbom3")
	manifest.Targets[1].ComponentSBOMSHA256 = testHash("component")
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)

	err := validateIntegrity(root, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "but other targets bind [NOTICE.txt]") {
		t.Fatalf("validateIntegrity() error = %v, want inconsistent evidence failure", err)
	}
}

func TestValidateVendoredModule(t *testing.T) {
	workDirectory := t.TempDir()
	moduleDirectory := t.TempDir()
	moduleImport := moduleRoot + "/linux/amd64"
	for _, file := range []struct {
		name     string
		contents string
	}{
		{"azurecosmosdriver.h", "header"},
		{"libazurecosmosdriver.a", "archive"},
	} {
		writeTestFile(t, filepath.Join(moduleDirectory, file.name), file.contents)
		writeTestFile(
			t,
			filepath.Join(workDirectory, "vendor", filepath.FromSlash(moduleImport), file.name),
			file.contents,
		)
	}

	if err := validateVendoredModule(workDirectory, moduleImport, moduleDirectory); err != nil {
		t.Fatalf("validateVendoredModule() error = %v", err)
	}

	writeTestFile(
		t,
		filepath.Join(workDirectory, "vendor", filepath.FromSlash(moduleImport), "libazurecosmosdriver.a"),
		"tampered",
	)
	err := validateVendoredModule(workDirectory, moduleImport, moduleDirectory)
	if err == nil || !strings.Contains(err.Error(), "differs from the generated module") {
		t.Fatalf("validateVendoredModule() error = %v, want hash mismatch", err)
	}
}

func TestGoModVendorPreservesNativeFiles(t *testing.T) {
	for _, withEvidence := range []bool{false, true} {
		t.Run(fmt.Sprintf("evidence=%t", withEvidence), func(t *testing.T) {
			root := writeFixture(t)
			if withEvidence {
				bindTestNotice(t, root, "Third-party notices\n")
				bindDefaultTestSBOMs(t, root)
			}
			moduleDirectory := filepath.Join(root, "linux", "amd64")
			moduleImport := moduleRoot + "/linux/amd64"
			workDirectory := t.TempDir()
			writeTestFile(
				t,
				filepath.Join(workDirectory, "go.mod"),
				fmt.Sprintf(
					"module cosmos-driver-vendor-test\n\ngo 1.25.0\n\nrequire %s v0.0.0\n\nreplace %s => %s\n",
					moduleImport,
					moduleImport,
					filepath.ToSlash(moduleDirectory),
				),
			)
			writeTestFile(
				t,
				filepath.Join(workDirectory, "main.go"),
				fmt.Sprintf("package main\n\nimport _ %q\n\nfunc main() {}\n", moduleImport),
			)

			command := exec.Command("go", "mod", "vendor")
			command.Dir = workDirectory
			command.Env = append(os.Environ(), "CGO_ENABLED=1", "GOOS=linux", "GOARCH=amd64")
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("go mod vendor failed: %v\n%s", err, output)
			}
			if err := validateVendoredModule(workDirectory, moduleImport, moduleDirectory); err != nil {
				t.Fatalf("validateVendoredModule() after go mod vendor error = %v", err)
			}
			for _, evidence := range []string{noticeFile, sbomFile, sbom3File, componentSBOMFile} {
				vendored := filepath.Join(workDirectory, "vendor", filepath.FromSlash(moduleImport), evidence)
				if got := isRegularFile(vendored); got != withEvidence {
					t.Fatalf("vendored %s present = %t, want %t", evidence, got, withEvidence)
				}
			}
		})
	}
}

func writeFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	moduleDirectory := filepath.Join(root, "linux", "amd64")
	header := "#define AZURECOSMOSDRIVER_H_VERSION \"0.1.0\"\nconst char *cosmos_version(void);\n"
	archive := "representative-static-archive"
	writeTestFile(t, filepath.Join(moduleDirectory, "go.mod"), "module github.com/Azure/azure-cosmos-driver/linux/amd64\n\ngo 1.25.0\n")
	writeTestFile(t, filepath.Join(moduleDirectory, "azurecosmosdriver.h"), header)
	writeTestFile(t, filepath.Join(moduleDirectory, "libazurecosmosdriver.a"), archive)
	writeTestFile(t, filepath.Join(moduleDirectory, "link_linux_amd64.go"), `// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License.

// Code generated by New-GoModules.ps1; DO NOT EDIT.
// Target: linux-amd64-glibc  triple: x86_64-unknown-linux-gnu

//go:build cgo && linux && amd64

package driver

// #cgo LDFLAGS: -L${SRCDIR} -lazurecosmosdriver -lgcc_s -lutil -lrt -lpthread -lm -ldl -lc
// #include "azurecosmosdriver.h"
import "C"
`)

	target := provenanceTarget{
		ID:                  "linux-amd64-glibc",
		Triple:              "x86_64-unknown-linux-gnu",
		ModulePath:          "linux/amd64",
		StaticLibraryPath:   "linux/amd64/libazurecosmosdriver.a",
		StaticLibrarySHA256: testHash(archive),
		HeaderSHA256:        testHash(header),
		Toolchain:           testTargetToolchain("x86_64-unknown-linux-gnu"),
	}
	manifest := provenance{
		SchemaVersion:          2,
		SourceCommit:           "85c4e1e01ee0b4c2dfdf9533dcad192b626af06d",
		NativeInterfaceCrate:   "azure_data_cosmos_driver_native",
		NativeInterfaceVersion: "0.1.0",
		RustDriverCrate:        "azure_data_cosmos_driver",
		RustDriverVersion:      "0.1.0",
		RustToolchain:          testProvenanceToolchain(),
		Targets:                []provenanceTarget{target},
	}
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
	writeTestFile(t, filepath.Join(root, "SHA256SUMS"), target.StaticLibrarySHA256+"  linux/amd64/libazurecosmosdriver.a\n")
	return root
}

func writeMatrixFixture(t *testing.T) string {
	t.Helper()
	specs := []struct {
		id         string
		triple     string
		modulePath string
	}{
		{"windows-amd64", "x86_64-pc-windows-gnu", "windows/amd64"},
		{"linux-amd64-glibc", "x86_64-unknown-linux-gnu", "linux/amd64"},
		{"linux-arm64-glibc", "aarch64-unknown-linux-gnu", "linux/arm64"},
		{"linux-amd64-musl", "x86_64-unknown-linux-musl", "linux/amd64-musl"},
		{"linux-arm64-musl", "aarch64-unknown-linux-musl", "linux/arm64-musl"},
		{"darwin-arm64", "aarch64-apple-darwin", "darwin/arm64"},
	}
	root := t.TempDir()
	header := "#define AZURECOSMOSDRIVER_H_VERSION \"0.1.0\"\nconst char *cosmos_version(void);\n"
	var targets []provenanceTarget
	var checksums strings.Builder
	for _, spec := range specs {
		parts := strings.Split(spec.modulePath, "/")
		goarch, _, _ := strings.Cut(parts[1], "-")
		archive := "representative-static-archive-" + spec.id
		moduleDirectory := filepath.Join(root, filepath.FromSlash(spec.modulePath))
		writeTestFile(t, filepath.Join(moduleDirectory, "go.mod"), fmt.Sprintf("module github.com/Azure/azure-cosmos-driver/%s\n\ngo 1.25.0\n", spec.modulePath))
		writeTestFile(t, filepath.Join(moduleDirectory, "azurecosmosdriver.h"), header)
		writeTestFile(t, filepath.Join(moduleDirectory, "libazurecosmosdriver.a"), archive)
		writeTestFile(t, filepath.Join(moduleDirectory, fmt.Sprintf("link_%s_%s.go", parts[0], goarch)), fmt.Sprintf(`// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License.

// Code generated by New-GoModules.ps1; DO NOT EDIT.
// Target: %s  triple: %s

//go:build cgo && %s && %s

package driver

// #cgo LDFLAGS: -L${SRCDIR} -lazurecosmosdriver
// #include "azurecosmosdriver.h"
import "C"
`, spec.id, spec.triple, parts[0], goarch))

		archiveHash := testHash(archive)
		staticLibraryPath := filepath.ToSlash(filepath.Join(spec.modulePath, "libazurecosmosdriver.a"))
		targets = append(targets, provenanceTarget{
			ID:                  spec.id,
			Triple:              spec.triple,
			ModulePath:          spec.modulePath,
			StaticLibraryPath:   staticLibraryPath,
			StaticLibrarySHA256: archiveHash,
			HeaderSHA256:        testHash(header),
			Toolchain:           testTargetToolchain(spec.triple),
		})
		fmt.Fprintf(&checksums, "%s  %s\n", archiveHash, staticLibraryPath)
	}
	writeTestJSON(t, filepath.Join(root, "provenance.json"), provenance{
		SchemaVersion:          2,
		SourceCommit:           "85c4e1e01ee0b4c2dfdf9533dcad192b626af06d",
		NativeInterfaceCrate:   "azure_data_cosmos_driver_native",
		NativeInterfaceVersion: "0.1.0",
		RustDriverCrate:        "azure_data_cosmos_driver",
		RustDriverVersion:      "0.1.0",
		RustToolchain:          testProvenanceToolchain(),
		Targets:                targets,
	})
	writeTestFile(t, filepath.Join(root, "SHA256SUMS"), checksums.String())
	return root
}

// bindTestNotice writes NOTICE.txt into the single-target fixture and binds it
// through a schema 3 provenance document.
func bindTestNotice(t *testing.T, root, contents string) {
	t.Helper()
	writeTestFile(t, filepath.Join(root, "linux", "amd64", noticeFile), contents)
	manifest := readTestProvenance(t, root)
	manifest.SchemaVersion = evidenceSchemaVersion
	manifest.Targets[0].NoticeSHA256 = testHash(contents)
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
}

func bindDefaultTestSBOMs(t *testing.T, root string) {
	t.Helper()
	archiveHash := readTestProvenance(t, root).Targets[0].StaticLibrarySHA256
	bindTestSBOMs(t, root, testSPDX22(archiveHash), testSPDX3(archiveHash))
}

// bindTestSBOMs binds the full bundle. The combined 1ES SBOM references the two 1ES documents.
func bindTestSBOMs(t *testing.T, root, spdx22, spdx3 string) {
	t.Helper()
	moduleDirectory := filepath.Join(root, "linux", "amd64")
	writeTestFile(t, filepath.Join(moduleDirectory, sbomFile), spdx22)
	writeTestFile(t, filepath.Join(moduleDirectory, sbom3File), spdx3)
	manifest := readTestProvenance(t, root)
	manifest.SchemaVersion = evidenceSchemaVersion
	manifest.Targets[0].SBOMSHA256 = testHash(spdx22)
	manifest.Targets[0].SBOMSPDX3SHA256 = testHash(spdx3)
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
	writeTestRootSBOM(t, root, spdx22, spdx3)
	bindTestComponentSBOM(t, root, testComponentSPDX(manifest.Targets[0].StaticLibrarySHA256, "MIT OR Apache-2.0"))
}

func writeTestRootSBOM(t *testing.T, root string, documents ...string) {
	t.Helper()
	type checksum struct {
		Algorithm     string `json:"algorithm"`
		ChecksumValue string `json:"checksumValue"`
	}
	type reference struct {
		ExternalDocumentID string   `json:"externalDocumentId"`
		SPDXDocument       string   `json:"spdxDocument"`
		Checksum           checksum `json:"checksum"`
	}
	references := make([]reference, 0, len(documents))
	for index, document := range documents {
		sum := sha1.Sum([]byte(document))
		references = append(references, reference{
			ExternalDocumentID: fmt.Sprintf("DocumentRef-target-%d", index),
			SPDXDocument:       fmt.Sprintf("https://sbom.microsoft/test/%d", index),
			Checksum:           checksum{"SHA1", hex.EncodeToString(sum[:])},
		})
	}
	writeTestJSON(t, filepath.Join(root, filepath.FromSlash(rootSBOMPath)), map[string]any{
		"spdxVersion":          "SPDX-2.2",
		"externalDocumentRefs": references,
	})
}

func testSPDX22(archiveSHA256 string) string {
	return fmt.Sprintf(`{"spdxVersion":"SPDX-2.2","SPDXID":"SPDXRef-DOCUMENT","documentNamespace":"https://sbom.microsoft/test/1","files":[{"fileName":"./libazurecosmosdriver.a","checksums":[{"algorithm":"SHA256","checksumValue":%q}]}]}`+"\n", archiveSHA256)
}

func testSPDX3(archiveSHA256 string) string {
	return fmt.Sprintf(`{"@context":"https://spdx.org/rdf/3.0.1/spdx-context.jsonld","@graph":[{"type":"software_File","name":"./libazurecosmosdriver.a","verifiedUsing":["urn:test:hash"]},{"type":"Hash","@id":"urn:test:hash","algorithm":"sha256","hashValue":%q}]}`+"\n", archiveSHA256)
}

// bindTestComponentSBOM writes the component SBOM into the single-target
// fixture and binds it through schema 3 provenance.
func bindTestComponentSBOM(t *testing.T, root, contents string) {
	t.Helper()
	writeTestFile(t, filepath.Join(root, "linux", "amd64", componentSBOMFile), contents)
	manifest := readTestProvenance(t, root)
	manifest.SchemaVersion = evidenceSchemaVersion
	manifest.Targets[0].ComponentSBOMSHA256 = testHash(contents)
	writeTestJSON(t, filepath.Join(root, "provenance.json"), manifest)
}

func testComponentSPDX(archiveSHA256, license string) string {
	return fmt.Sprintf(`{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","documentNamespace":"https://github.com/Azure/azure-sdk-for-rust/spdx/test","files":[{"SPDXID":"SPDXRef-File-archive","fileName":"./libazurecosmosdriver.a","checksums":[{"algorithm":"SHA256","checksumValue":%q}]}],"packages":[{"SPDXID":"SPDXRef-Package-alpha","name":"alpha","versionInfo":"1.0.0","licenseDeclared":%q}],"relationships":[{"spdxElementId":"SPDXRef-DOCUMENT","relationshipType":"DESCRIBES","relatedSpdxElement":"SPDXRef-File-archive"}]}`+"\n", archiveSHA256, license)
}

func readTestProvenance(t *testing.T, root string) provenance {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(root, "provenance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest provenance
	if err := json.Unmarshal(contents, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func writeTestJSON(t *testing.T, filename string, value any) {
	t.Helper()
	contents, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filename, string(contents)+"\n")
}

func writeTestFile(t *testing.T, filename, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func commitFixture(t *testing.T, root string) {
	t.Helper()
	for _, arguments := range [][]string{
		{"init", "--quiet"},
		{"add", "."},
		{"-c", "user.name=Validator Test", "-c", "user.email=validator@example.invalid", "commit", "--quiet", "-m", "fixture"},
	} {
		command := exec.Command("git", arguments...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %s failed: %v\n%s", strings.Join(arguments, " "), err, output)
		}
	}
}

func testProvenanceToolchain() provenanceToolchain {
	return provenanceToolchain{
		Provider:                "microsoft",
		Manager:                 "msrustup",
		ManagerVersion:          "msrustup 5.7.1-20260901.1",
		Channel:                 "ms-prod-1.95",
		InstallerPackageVersion: "1.95.0-ms-20260618.5",
		RustcRelease:            "1.95.0",
		RustcCommitHash:         "ed80dadd6a554c8b82a54f4b9a22ec7b36b514a7",
		CargoVersion:            "cargo 1.95.0 (1.95.0-ms-20260618.5+ed80dadd6a)",
	}
}

func testTargetToolchain(triple string) targetToolchain {
	return targetToolchain{
		SelectedToolchain:        "ms-prod-1.95",
		Sysroot:                  "/toolchain",
		RustcExecutable:          "/toolchain/bin/rustc",
		CargoExecutable:          "/toolchain/bin/cargo",
		InstallerRustcExecutable: "/installer/bin/rustc",
		InstallerCargoExecutable: "/installer/bin/cargo",
		RustcVerboseVersion:      "rustc 1.95.0 (ed80dadd6a 2026-06-18)",
		Target:                   triple,
		Linker: provenanceLinker{
			Command:    "cc",
			Executable: "/usr/bin/cc",
			Version:    "cc 1.0",
		},
	}
}

func testHash(contents string) string {
	sum := sha256.Sum256([]byte(contents))
	return hex.EncodeToString(sum[:])
}
