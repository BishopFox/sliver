package configs

/*
	Sliver Implant Framework
	Copyright (C) 2021  Bishop Fox

	This program is free software: you can redistribute it and/or modify
	it under the terms of the GNU General Public License as published by
	the Free Software Foundation, either version 3 of the License, or
	(at your option) any later version.

	This program is distributed in the hope that it will be useful,
	but WITHOUT ANY WARRANTY; without even the implied warranty of
	MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
	GNU General Public License for more details.

	You should have received a copy of the GNU General Public License
	along with this program.  If not, see <https://www.gnu.org/licenses/>.

*/
import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bishopfox/sliver/client/assets"
	"github.com/bishopfox/sliver/protobuf/clientpb"
)

func TestHTTPC2ConfigToAssetsFileMapsFields(t *testing.T) {
	config := &clientpb.HTTPC2Config{
		Name: "default",
		ImplantConfig: &clientpb.HTTPC2ImplantConfig{
			UserAgent:          "Mozilla/5.0",
			ChromeBaseVersion:  106,
			MacOSVersion:       "10_15_7",
			NonceQueryArgChars: "abc",
			NonceQueryLength:   2,
			NonceMode:          "UrlParam",
			MaxFileGen:         4,
			MinFileGen:         2,
			MaxPathGen:         3,
			MinPathGen:         1, // must not be confused with MinFileGen
			MaxPathLength:      5,
			MinPathLength:      2,
			Extensions:         []string{"js", "php"},
			Headers: []*clientpb.HTTPC2Header{
				{Name: "Accept", Value: "*/*", Probability: 50, Method: "GET"},
			},
			ExtraURLParameters: []*clientpb.HTTPC2URLParameter{
				{Name: "session", Value: "token", Probability: 100},
			},
			PathSegments: []*clientpb.HTTPC2PathSegment{
				{IsFile: true, Value: "jquery.min.js"},
				{IsFile: false, Value: "assets"},
			},
		},
		ServerConfig: &clientpb.HTTPC2ServerConfig{
			RandomVersionHeaders: true,
			Headers: []*clientpb.HTTPC2Header{
				{Name: "Cache-Control", Value: "no-store", Probability: 100, Method: "GET"},
			},
			Cookies: []*clientpb.HTTPC2Cookie{
				{Name: "JSESSIONID"},
				{Name: "rememberMe"},
			},
		},
	}

	fileConfig := httpC2ConfigToAssetsFile(config)

	if fileConfig.ImplantConfig.MinPathGen != 1 || fileConfig.ImplantConfig.MinFileGen != 2 {
		t.Errorf("MinPathGen/MinFileGen mapping broken: min_paths=%d min_files=%d",
			fileConfig.ImplantConfig.MinPathGen, fileConfig.ImplantConfig.MinFileGen)
	}
	if fileConfig.ImplantConfig.UserAgent != "Mozilla/5.0" {
		t.Errorf("user agent not mapped: %q", fileConfig.ImplantConfig.UserAgent)
	}
	if len(fileConfig.ImplantConfig.Files) != 1 || fileConfig.ImplantConfig.Files[0] != "jquery.min.js" {
		t.Errorf("file path segments not mapped: %v", fileConfig.ImplantConfig.Files)
	}
	if len(fileConfig.ImplantConfig.Paths) != 1 || fileConfig.ImplantConfig.Paths[0] != "assets" {
		t.Errorf("path segments not mapped: %v", fileConfig.ImplantConfig.Paths)
	}
	if len(fileConfig.ImplantConfig.Headers) != 1 || fileConfig.ImplantConfig.Headers[0].Probability != 50 {
		t.Errorf("implant headers not mapped: %+v", fileConfig.ImplantConfig.Headers)
	}
	if len(fileConfig.ImplantConfig.URLParameters) != 1 || fileConfig.ImplantConfig.URLParameters[0].Name != "session" {
		t.Errorf("url parameters not mapped: %+v", fileConfig.ImplantConfig.URLParameters)
	}
	if !fileConfig.ServerConfig.RandomVersionHeaders {
		t.Error("random_version_headers not mapped")
	}
	if len(fileConfig.ServerConfig.Headers) != 1 || fileConfig.ServerConfig.Headers[0].Name != "Cache-Control" {
		t.Errorf("server headers not mapped: %+v", fileConfig.ServerConfig.Headers)
	}
	if len(fileConfig.ServerConfig.Cookies) != 2 || fileConfig.ServerConfig.Cookies[0] != "JSESSIONID" {
		t.Errorf("cookies not mapped: %v", fileConfig.ServerConfig.Cookies)
	}
}

func TestWriteHTTPC2ConfigFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SLIVER_ROOT_DIR", root)

	config := GenerateDefaultHTTPC2Config()
	config.Name = "default"

	configPath := GetHTTPC2ConfigPath()
	if want := filepath.Join(root, "configs", "http-c2.json"); configPath != want {
		t.Fatalf("expected config path %s, got %s", want, configPath)
	}

	if err := WriteHTTPC2ConfigFile(config); err != nil {
		t.Fatalf("WriteHTTPC2ConfigFile: %s", err)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("reading written config: %s", err)
	}

	var roundTripped map[string]any
	if err := json.Unmarshal(data, &roundTripped); err != nil {
		t.Fatalf("written file is not valid JSON: %s", err)
	}
	for _, key := range []string{"implant_config", "server_config"} {
		if _, ok := roundTripped[key]; !ok {
			t.Errorf("written config missing documented top-level key %q", key)
		}
	}

	// Rewriting over the existing file must keep it valid (atomic replace).
	if err := WriteHTTPC2ConfigFile(config); err != nil {
		t.Fatalf("second WriteHTTPC2ConfigFile: %s", err)
	}
	if err := json.Unmarshal(data, &roundTripped); err != nil {
		t.Fatalf("config corrupted after rewrite: %s", err)
	}
}

func TestWriteHTTPC2ConfigFileNil(t *testing.T) {
	if err := WriteHTTPC2ConfigFile(nil); err == nil {
		t.Fatal("expected error for nil config")
	}
}

func TestHTTPC2ConfigFromAssetsFileMapsFields(t *testing.T) {
	fileConfig := &assets.HTTPC2Config{
		ImplantConfig: assets.HTTPC2ImplantConfig{
			UserAgent:          "Mozilla/5.0",
			ChromeBaseVersion:  106,
			MacOSVersion:       "10_15_7",
			NonceQueryArgChars: "abc",
			NonceQueryLength:   2,
			NonceMode:          "UrlParam",
			MaxFileGen:         4,
			MinFileGen:         2,
			MaxPathGen:         3,
			MinPathGen:         1,
			MaxPathLength:      5,
			MinPathLength:      2,
			Extensions:         []string{"js", "php"},
			Headers: []assets.NameValueProbability{
				{Name: "Accept", Value: "*/*", Probability: 50, Method: "GET"},
			},
			URLParameters: []assets.NameValueProbability{
				{Name: "session", Value: "token", Probability: 100},
			},
			Files: []string{"jquery.min.js"},
			Paths: []string{"assets"},
		},
		ServerConfig: assets.HTTPC2ServerConfig{
			RandomVersionHeaders: true,
			Headers: []assets.NameValueProbability{
				{Name: "Cache-Control", Value: "no-store", Probability: 100, Method: "GET"},
			},
			Cookies: []string{"JSESSIONID", "rememberMe"},
		},
	}

	config := HTTPC2ConfigFromAssetsFile("malleable", fileConfig)

	if config.Name != "malleable" {
		t.Errorf("profile name not applied: %q", config.Name)
	}
	ic := config.ImplantConfig
	if ic.MinPathGen != 1 || ic.MinFileGen != 2 {
		t.Errorf("MinPathGen/MinFileGen mapping broken: min_paths=%d min_files=%d", ic.MinPathGen, ic.MinFileGen)
	}
	if ic.UserAgent != "Mozilla/5.0" {
		t.Errorf("user agent not mapped: %q", ic.UserAgent)
	}
	if len(ic.PathSegments) != 2 {
		t.Fatalf("expected 2 path segments, got %d", len(ic.PathSegments))
	}
	if !ic.PathSegments[0].IsFile || ic.PathSegments[0].Value != "jquery.min.js" {
		t.Errorf("first segment should be the file: %+v", ic.PathSegments[0])
	}
	if ic.PathSegments[1].IsFile || ic.PathSegments[1].Value != "assets" {
		t.Errorf("second segment should be the directory: %+v", ic.PathSegments[1])
	}
	if len(ic.Headers) != 1 || ic.Headers[0].Name != "Accept" || ic.Headers[0].Probability != 50 {
		t.Errorf("implant headers not mapped: %+v", ic.Headers)
	}
	if len(ic.ExtraURLParameters) != 1 || ic.ExtraURLParameters[0].Name != "session" {
		t.Errorf("url parameters not mapped: %+v", ic.ExtraURLParameters)
	}
	sc := config.ServerConfig
	if !sc.RandomVersionHeaders {
		t.Error("random_version_headers not mapped")
	}
	if len(sc.Headers) != 1 || sc.Headers[0].Name != "Cache-Control" || sc.Headers[0].Method != "GET" {
		t.Errorf("server headers not mapped: %+v", sc.Headers)
	}
	if len(sc.Cookies) != 2 || sc.Cookies[0].Name != "JSESSIONID" || sc.Cookies[1].Name != "rememberMe" {
		t.Errorf("cookies not mapped: %+v", sc.Cookies)
	}
}

func TestHTTPC2ConfigFileRoundTrip(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SLIVER_ROOT_DIR", root)

	original := GenerateDefaultHTTPC2Config()
	original.Name = "default"

	if err := WriteHTTPC2ConfigFile(original); err != nil {
		t.Fatalf("WriteHTTPC2ConfigFile: %s", err)
	}

	loaded, err := LoadHTTPC2ConfigFile("default")
	if err != nil {
		t.Fatalf("LoadHTTPC2ConfigFile: %s", err)
	}

	if loaded.Name != "default" {
		t.Errorf("expected profile name 'default', got %q", loaded.Name)
	}
	if !HTTPC2ConfigsEqual(original, loaded) {
		t.Error("round-tripped config does not equal the original default profile")
	}
}

func TestHTTPC2ConfigsEqualDetectsDifferences(t *testing.T) {
	base := GenerateDefaultHTTPC2Config()
	base.Name = "default"

	same := GenerateDefaultHTTPC2Config()
	same.Name = "default"
	if !HTTPC2ConfigsEqual(base, same) {
		t.Error("identical configs should be equal")
	}

	// Metadata differences must not break equality.
	base.ID = "some-id"
	base.Created = 12345
	if !HTTPC2ConfigsEqual(base, same) {
		t.Error("metadata-only differences should still be equal")
	}
	base.ID, base.Created = "", 0

	different := GenerateDefaultHTTPC2Config()
	different.ImplantConfig.MinPathGen = base.ImplantConfig.MinPathGen + 1
	if HTTPC2ConfigsEqual(base, different) {
		t.Error("MinPathGen difference not detected")
	}

	different = GenerateDefaultHTTPC2Config()
	different.ServerConfig.Cookies = different.ServerConfig.Cookies[:1]
	if HTTPC2ConfigsEqual(base, different) {
		t.Error("cookie list difference not detected")
	}

	if HTTPC2ConfigsEqual(nil, base) || HTTPC2ConfigsEqual(base, nil) {
		t.Error("nil configs should not be equal to non-nil")
	}
}

func TestLoadHTTPC2ConfigFileMissing(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SLIVER_ROOT_DIR", root)

	_, err := LoadHTTPC2ConfigFile("default")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
}

func TestLoadHTTPC2ConfigFileInvalidJSON(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SLIVER_ROOT_DIR", root)

	configPath := GetHTTPC2ConfigPath()
	if err := os.MkdirAll(filepath.Dir(configPath), 0700); err != nil {
		t.Fatalf("mkdir: %s", err)
	}
	if err := os.WriteFile(configPath, []byte("{not json"), 0600); err != nil {
		t.Fatalf("write: %s", err)
	}

	_, err := LoadHTTPC2ConfigFile("default")
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid JSON should not masquerade as a missing file")
	}

	var jsonErr *json.SyntaxError
	if !errors.As(err, &jsonErr) {
		t.Fatalf("expected wrapped json.SyntaxError, got %T: %v", err, err)
	}
}

func TestLoadHTTPC2ConfigFileStripsUTF8BOM(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SLIVER_ROOT_DIR", root)

	configPath := GetHTTPC2ConfigPath()
	if err := os.MkdirAll(filepath.Dir(configPath), 0700); err != nil {
		t.Fatalf("mkdir: %s", err)
	}

	original := GenerateDefaultHTTPC2Config()
	data, err := json.MarshalIndent(httpC2ConfigToAssetsFile(original), "", "  ")
	if err != nil {
		t.Fatalf("marshal: %s", err)
	}
	withBOM := append([]byte{0xEF, 0xBB, 0xBF}, data...)
	if err := os.WriteFile(configPath, withBOM, 0600); err != nil {
		t.Fatalf("write: %s", err)
	}

	loaded, err := LoadHTTPC2ConfigFile("default")
	if err != nil {
		t.Fatalf("LoadHTTPC2ConfigFile with BOM: %s", err)
	}
	if !HTTPC2ConfigsEqual(original, loaded) {
		t.Error("BOM-prefixed file did not round-trip to the original profile")
	}
}
