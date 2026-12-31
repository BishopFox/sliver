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
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	clientassets "github.com/bishopfox/sliver/client/assets"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/assets"
)

// httpC2ConfigFileName is the base name of the HTTP C2 config file that is
// materialized on disk under the configs directory.
const httpC2ConfigFileName = "http-c2.json"

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// GetHTTPC2ConfigPath returns the full path to the HTTP C2 config file
// (~/.sliver/configs/http-c2.json), matching the location documented in the
// HTTP(S)-C2 guide.
func GetHTTPC2ConfigPath() string {
	appDir := assets.GetRootAppDir()
	return filepath.Join(appDir, "configs", httpC2ConfigFileName)
}

// WriteHTTPC2ConfigFile persists the HTTP C2 config to
// ~/.sliver/configs/http-c2.json in the documented snake_case JSON format.
//
// The database remains the source of truth for C2 profiles; this file is a
// generated artifact so operators can inspect and reference the procedural
// HTTP C2 configuration. It is written atomically and never clobbers an
// existing symlink target.
func WriteHTTPC2ConfigFile(config *clientpb.HTTPC2Config) error {
	if config == nil {
		return fmt.Errorf("nil HTTP C2 config")
	}
	fileConfig := httpC2ConfigToAssetsFile(config)
	data, err := json.MarshalIndent(fileConfig, "", "  ")
	if err != nil {
		return err
	}
	configPath := GetHTTPC2ConfigPath()
	httpC2ConfigLog.Infof("Saving HTTP C2 config file to %s", configPath)
	if err := atomicWriteConfig(configPath, data); err != nil {
		httpC2ConfigLog.Errorf("Failed to write HTTP C2 config file %s: %s", configPath, err)
		return err
	}
	return nil
}

// LoadHTTPC2ConfigFile reads and parses ~/.sliver/configs/http-c2.json in the
// documented snake_case JSON format and converts it to its protobuf (database)
// representation, tagged with the given profile name. A missing file yields an
// os.ErrNotExist-wrapped error so callers can distinguish "never created" from
// "present but unreadable".
func LoadHTTPC2ConfigFile(profileName string) (*clientpb.HTTPC2Config, error) {
	configPath := GetHTTPC2ConfigPath()
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var fileConfig clientassets.HTTPC2Config
	// Tolerate a UTF-8 BOM: editors and PowerShell's Set-Content -Encoding UTF8
	// commonly prepend one, and encoding/json rejects it.
	data = bytes.TrimPrefix(data, utf8BOM)
	if err := json.Unmarshal(data, &fileConfig); err != nil {
		return nil, fmt.Errorf("parse %s: %w", configPath, err)
	}
	return HTTPC2ConfigFromAssetsFile(profileName, &fileConfig), nil
}

// HTTPC2ConfigFromAssetsFile converts the snake_case JSON file format back
// into the protobuf HTTP C2 config (the database representation). It is the
// inverse of httpC2ConfigToAssetsFile and mirrors the client's
// c2profiles import conversion.
func HTTPC2ConfigFromAssetsFile(profileName string, config *clientassets.HTTPC2Config) *clientpb.HTTPC2Config {
	httpC2URLParameters := []*clientpb.HTTPC2URLParameter{}
	httpC2Headers := []*clientpb.HTTPC2Header{}
	pathSegments := []*clientpb.HTTPC2PathSegment{}

	for _, file := range config.ImplantConfig.Files {
		pathSegments = append(pathSegments, &clientpb.HTTPC2PathSegment{
			IsFile: true,
			Value:  file,
		})
	}

	for _, path := range config.ImplantConfig.Paths {
		pathSegments = append(pathSegments, &clientpb.HTTPC2PathSegment{
			IsFile: false,
			Value:  path,
		})
	}

	for _, clientHeader := range config.ImplantConfig.Headers {
		httpC2Headers = append(httpC2Headers, &clientpb.HTTPC2Header{
			Method:      clientHeader.Method,
			Name:        clientHeader.Name,
			Value:       clientHeader.Value,
			Probability: int32(clientHeader.Probability),
		})
	}

	for _, urlParameter := range config.ImplantConfig.URLParameters {
		httpC2URLParameters = append(httpC2URLParameters, &clientpb.HTTPC2URLParameter{
			Method:      urlParameter.Method,
			Name:        urlParameter.Name,
			Value:       urlParameter.Value,
			Probability: int32(urlParameter.Probability),
		})
	}

	implantConfig := &clientpb.HTTPC2ImplantConfig{
		UserAgent:          config.ImplantConfig.UserAgent,
		ChromeBaseVersion:  int32(config.ImplantConfig.ChromeBaseVersion),
		MacOSVersion:       config.ImplantConfig.MacOSVersion,
		NonceQueryArgChars: config.ImplantConfig.NonceQueryArgChars,
		NonceQueryLength:   int32(config.ImplantConfig.NonceQueryLength),
		NonceMode:          config.ImplantConfig.NonceMode,
		ExtraURLParameters: httpC2URLParameters,
		Headers:            httpC2Headers,
		MaxFileGen:         int32(config.ImplantConfig.MaxFileGen),
		MinFileGen:         int32(config.ImplantConfig.MinFileGen),
		MaxPathGen:         int32(config.ImplantConfig.MaxPathGen),
		MinPathGen:         int32(config.ImplantConfig.MinPathGen),
		MaxPathLength:      int32(config.ImplantConfig.MaxPathLength),
		MinPathLength:      int32(config.ImplantConfig.MinPathLength),
		Extensions:         config.ImplantConfig.Extensions,
		PathSegments:       pathSegments,
	}

	serverHeaders := []*clientpb.HTTPC2Header{}
	for _, serverHeader := range config.ServerConfig.Headers {
		serverHeaders = append(serverHeaders, &clientpb.HTTPC2Header{
			Method:      serverHeader.Method,
			Name:        serverHeader.Name,
			Value:       serverHeader.Value,
			Probability: int32(serverHeader.Probability),
		})
	}

	serverCookies := []*clientpb.HTTPC2Cookie{}
	for _, cookie := range config.ServerConfig.Cookies {
		serverCookies = append(serverCookies, &clientpb.HTTPC2Cookie{
			Name: cookie,
		})
	}
	serverConfig := &clientpb.HTTPC2ServerConfig{
		RandomVersionHeaders: config.ServerConfig.RandomVersionHeaders,
		Headers:              serverHeaders,
		Cookies:              serverCookies,
	}

	return &clientpb.HTTPC2Config{
		Name:          profileName,
		ImplantConfig: implantConfig,
		ServerConfig:  serverConfig,
	}
}

// HTTPC2ConfigsEqual reports whether two HTTP C2 configs are equivalent by
// comparing their canonical file representations. Metadata fields (IDs,
// timestamps, profile name) are ignored so an operator-edited file can be
// compared against the stored profile.
func HTTPC2ConfigsEqual(a, b *clientpb.HTTPC2Config) bool {
	if a == nil || b == nil {
		return a == b
	}
	ja, err := json.Marshal(httpC2ConfigToAssetsFile(a))
	if err != nil {
		return false
	}
	jb, err := json.Marshal(httpC2ConfigToAssetsFile(b))
	if err != nil {
		return false
	}
	return string(ja) == string(jb)
}

// httpC2ConfigToAssetsFile converts the protobuf HTTP C2 config (the database
// representation) into the snake_case JSON file format stored in
// ~/.sliver/configs/http-c2.json. Empty header/parameter lists marshal as
// null, matching the documented defaults.
func httpC2ConfigToAssetsFile(config *clientpb.HTTPC2Config) *clientassets.HTTPC2Config {
	implantConfig := clientassets.HTTPC2ImplantConfig{}
	serverConfig := clientassets.HTTPC2ServerConfig{}

	if config.ImplantConfig != nil {
		implantConfig = clientassets.HTTPC2ImplantConfig{
			UserAgent:          config.ImplantConfig.UserAgent,
			ChromeBaseVersion:  int(config.ImplantConfig.ChromeBaseVersion),
			MacOSVersion:       config.ImplantConfig.MacOSVersion,
			NonceQueryArgChars: config.ImplantConfig.NonceQueryArgChars,
			NonceQueryLength:   int(config.ImplantConfig.NonceQueryLength),
			NonceMode:          config.ImplantConfig.NonceMode,
			MaxFileGen:         int(config.ImplantConfig.MaxFileGen),
			MinFileGen:         int(config.ImplantConfig.MinFileGen),
			MaxPathGen:         int(config.ImplantConfig.MaxPathGen),
			MinPathGen:         int(config.ImplantConfig.MinPathGen),
			MaxPathLength:      int(config.ImplantConfig.MaxPathLength),
			MinPathLength:      int(config.ImplantConfig.MinPathLength),
			Extensions:         config.ImplantConfig.Extensions,
		}

		for _, header := range config.ImplantConfig.Headers {
			implantConfig.Headers = append(implantConfig.Headers, clientassets.NameValueProbability{
				Name: header.Name, Value: header.Value,
				Probability: int(header.Probability), Method: header.Method,
			})
		}
		for _, urlParameter := range config.ImplantConfig.ExtraURLParameters {
			implantConfig.URLParameters = append(implantConfig.URLParameters, clientassets.NameValueProbability{
				Name: urlParameter.Name, Value: urlParameter.Value,
				Probability: int(urlParameter.Probability),
			})
		}
		for _, pathSegment := range config.ImplantConfig.PathSegments {
			if pathSegment.IsFile {
				implantConfig.Files = append(implantConfig.Files, pathSegment.Value)
			} else {
				implantConfig.Paths = append(implantConfig.Paths, pathSegment.Value)
			}
		}
	}

	if config.ServerConfig != nil {
		serverConfig = clientassets.HTTPC2ServerConfig{
			RandomVersionHeaders: config.ServerConfig.RandomVersionHeaders,
		}
		for _, header := range config.ServerConfig.Headers {
			serverConfig.Headers = append(serverConfig.Headers, clientassets.NameValueProbability{
				Name: header.Name, Value: header.Value,
				Probability: int(header.Probability), Method: header.Method,
			})
		}
		for _, cookie := range config.ServerConfig.Cookies {
			serverConfig.Cookies = append(serverConfig.Cookies, cookie.Name)
		}
	}

	return &clientassets.HTTPC2Config{
		ImplantConfig: implantConfig,
		ServerConfig:  serverConfig,
	}
}
