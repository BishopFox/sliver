package cli

/*
	Sliver Implant Framework
	Copyright (C) 2026  Bishop Fox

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
	"testing"

	"github.com/bishopfox/sliver/client/console"
	consts "github.com/bishopfox/sliver/client/constants"
)

func TestRootCmdIncludesArmorySubcommand(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{consts.ArmoryStr})
	if err != nil {
		t.Fatalf("expected armory subcommand on rootCmd, got error: %v", err)
	}
	if cmd == nil || cmd.Name() != consts.ArmoryStr {
		t.Fatalf("resolved command = %v, want %q", cmd, consts.ArmoryStr)
	}
	if cmd.GroupID != "" {
		t.Fatalf("root armory command GroupID = %q, want empty string", cmd.GroupID)
	}
}

func TestArmoryInstallSupportsMultiArgsAndYesFlag(t *testing.T) {
	con := console.NewConsole(false)
	cmd := armoryCmd(con)

	installCmd, _, err := cmd.Find([]string{consts.InstallStr})
	if err != nil {
		t.Fatalf("find install subcommand: %v", err)
	}
	if err := installCmd.Args(installCmd, []string{"rubeus", "seatbelt", "sharpview"}); err != nil {
		t.Fatalf("expected install command to accept multiple package names, got error: %v", err)
	}

	yesFlag := installCmd.Flags().Lookup("yes")
	if yesFlag == nil {
		t.Fatal("expected --yes flag on armory install")
	}
	if yesFlag.Shorthand != "y" {
		t.Fatalf("armory install --yes shorthand = %q, want %q", yesFlag.Shorthand, "y")
	}
}

func TestArmoryUpdateSupportsYesFlag(t *testing.T) {
	con := console.NewConsole(false)
	cmd := armoryCmd(con)

	updateCmd, _, err := cmd.Find([]string{consts.UpdateStr})
	if err != nil {
		t.Fatalf("find update subcommand: %v", err)
	}

	yesFlag := updateCmd.Flags().Lookup("yes")
	if yesFlag == nil {
		t.Fatal("expected --yes flag on armory update")
	}
	if yesFlag.Shorthand != "y" {
		t.Fatalf("armory update --yes shorthand = %q, want %q", yesFlag.Shorthand, "y")
	}
}
