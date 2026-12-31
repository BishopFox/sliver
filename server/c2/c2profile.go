package c2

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
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/configs"
	"github.com/bishopfox/sliver/server/db"
)

func SetupDefaultC2Profiles() {

	config, err := db.LoadHTTPC2ConfigByName(constants.DefaultC2Profile)
	if err != nil {
		log.Printf("Error:\n%s", err)
		os.Exit(-1)
	}

	if config.Name == "" {
		defaultConfig := configs.GenerateDefaultHTTPC2Config()
		err = db.SaveHTTPC2Config(defaultConfig)
		if err != nil {
			log.Printf("Error:\n%s", err)
			os.Exit(-1)
		}
		config = defaultConfig
	}

	// The HTTP C2 config file (~/.sliver/configs/http-c2.json), when present,
	// is authoritative: sync it into the database so operator edits to the
	// file take effect, matching the documented HTTP(S)-C2 workflow. The
	// database remains the source of truth for everything after startup.
	synced, syncErr := syncDefaultHTTPC2ConfigFromFile()
	if syncErr != nil {
		// Leave the (invalid) file in place for inspection and keep running
		// from the stored profile.
		log.Printf("Warning: %s", syncErr)
		return
	}
	if synced != nil {
		config = synced
	}

	// Materialize the HTTP C2 config file (~/.sliver/configs/http-c2.json) so
	// the procedural HTTP C2 configuration is available on disk, as documented
	// in the HTTP(S)-C2 guide. A failure here is non-fatal: the server
	// continues to operate normally from the database.
	if err := configs.WriteHTTPC2ConfigFile(config); err != nil {
		log.Printf("Warning: failed to write HTTP C2 config file: %s", err)
	}
}

// syncDefaultHTTPC2ConfigFromFile loads the default HTTP C2 config file and,
// when it differs from the stored profile, applies it to the database using
// the same update path as the client's `c2profiles import` command.
//
// It returns the config that should be considered current (or nil when no
// file exists yet, in which case the caller materializes the file from the
// database), or an error when the file exists but cannot be applied.
//
// Future C2 profile types (DNS, etc.) should follow this same pattern: a
// loadable file representation, an equality check against the stored profile,
// and an apply step that reuses the existing database update helpers.
func syncDefaultHTTPC2ConfigFromFile() (*clientpb.HTTPC2Config, error) {
	fileConfig, err := configs.LoadHTTPC2ConfigFile(constants.DefaultC2Profile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	if err := configs.CheckHTTPC2ConfigErrors(fileConfig); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", configs.GetHTTPC2ConfigPath(), err)
	}

	stored, err := db.LoadHTTPC2ConfigByName(constants.DefaultC2Profile)
	if err != nil {
		return nil, fmt.Errorf("load stored HTTP C2 profile: %w", err)
	}

	if stored.Name != "" && configs.HTTPC2ConfigsEqual(fileConfig, stored) {
		return stored, nil
	}

	if stored.Name == "" {
		if err := db.SaveHTTPC2Config(fileConfig); err != nil {
			return nil, fmt.Errorf("save HTTP C2 profile from file: %w", err)
		}
		log.Printf("HTTP C2 config file applied: stored profile %q created from file", constants.DefaultC2Profile)
		return fileConfig, nil
	}

	if err := db.HTTPC2ConfigUpdate(fileConfig, stored); err != nil {
		return nil, fmt.Errorf("update HTTP C2 profile from file: %w", err)
	}
	log.Printf("HTTP C2 config file applied: stored profile %q updated from file", constants.DefaultC2Profile)
	return fileConfig, nil
}
