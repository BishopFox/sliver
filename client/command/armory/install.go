package armory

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
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bishopfox/sliver/client/assets"
	"github.com/bishopfox/sliver/client/command/alias"
	"github.com/bishopfox/sliver/client/command/extensions"
	"github.com/bishopfox/sliver/client/console"
	"github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/client/forms"
	"github.com/bishopfox/sliver/util/minisign"
)

// ErrPackageNotFound - The package was not found
var ErrPackageNotFound = errors.New("package not found")
var ErrPackageAlreadyInstalled = errors.New("package is already installed")

const (
	doNotInstallOption      = "Do not install this package"
	doNotInstallPackageName = "do not install"
)

// ArmoryInstallCmd - The armory install command
func ArmoryInstallCmd(cmd *cobra.Command, con *console.SliverClient, args []string) {
	names := append([]string(nil), args...)
	forceInstallation, err := cmd.Flags().GetBool("force")
	if err != nil {
		con.PrintErrorf("Could not parse %q flag: %s\n", "force", err)
		return
	}
	assumeYes, err := cmd.Flags().GetBool("yes")
	if err != nil {
		con.PrintErrorf("Could not parse %q flag: %s\n", "yes", err)
		return
	}
	promptToOverwrite := !forceInstallation && !assumeYes

	if len(names) == 0 && assumeYes {
		con.PrintErrorf("Cannot use --yes without specifying at least one package name, bundle, or \"all\"\n")
		return
	}

	armoryName, err := cmd.Flags().GetString("armory")
	if err != nil {
		con.PrintErrorf("Could not parse %q flag: %s\n", "armory", err)
		return
	}

	// Find PK for the armory name
	armoryPK := getArmoryPublicKey(armoryName)

	// If the armory with the name is not found, print a warning
	if cmd.Flags().Changed("armory") && armoryPK == "" {
		con.PrintWarnf("Could not find a configured armory named %q - searching all configured armories\n\n", armoryName)
	}

	clientConfig := parseArmoryHTTPConfig(cmd)
	refresh(clientConfig)

	if len(names) == 0 {
		armoryFilterName := ""
		if armoryPK != "" {
			armoryFilterName = armoryName
		}
		options := armoryInstallOptions(armoryPK, armoryFilterName)
		if len(options) == 0 {
			con.PrintInfof("No packages or bundles found\n")
			return
		}
		result, err := forms.ArmoryInstallForm(options)
		if err != nil {
			if errors.Is(err, forms.ErrUserAborted) {
				return
			}
			con.PrintErrorf("Armory install form failed: %s\n", err)
			return
		}
		if len(result.SelectedNames) == 0 {
			return
		}
		names = result.SelectedNames
	}
	if len(names) == 0 {
		con.PrintErrorf("A package or bundle name is required")
		return
	}
	if slices.Contains(names, "all") {
		names = []string{"all"}
	}

	for _, name := range names {
		if name == "" {
			continue
		}

		promptOverwrite := promptToOverwrite
		if name == "all" {
			if !assumeYes {
				aliases, extensions := packageManifestsInCache()
				aliasCount, extCount := countUniqueCommandsFromManifests(aliases, extensions)
				confirm := false
				pluralAliases := "es"
				if aliasCount == 1 {
					pluralAliases = ""
				}
				pluralExtensions := "s"
				if extCount == 1 {
					pluralExtensions = ""
				}
				forms.Confirm(fmt.Sprintf("Install %d alias%s and %d extension%s?",
					aliasCount, pluralAliases, extCount, pluralExtensions,
				), &confirm)
				if !confirm {
					return
				}
			}
			promptOverwrite = false
		}

		err = installPackageByName(name, armoryPK, forceInstallation, promptOverwrite, !assumeYes, clientConfig, con)
		if err == nil {
			continue
		}
		if errors.Is(err, ErrPackageNotFound) {
			bundles := bundlesInCache()
			for _, bundle := range bundles {
				if bundle.Name == name {
					installBundle(bundle, armoryPK, forceInstallation, !assumeYes, clientConfig, con)
					err = nil
					break
				}
			}
			if err == nil {
				continue
			}
			// If we have made it here, then there was not a bundle or package that matched the provided name
			if armoryPK == "" {
				con.PrintErrorf("No package or bundle named %q was found\n", name)
			} else {
				con.PrintErrorf("No package or bundle named %q was found in armory %s\n", name, armoryName)
			}
		} else if errors.Is(err, ErrPackageAlreadyInstalled) {
			con.PrintErrorf("Package %q is already installed - use the force option to overwrite it\n", name)
		} else {
			con.PrintErrorf("Could not install package: %s\n", err)
		}
	}

}

func installBundle(bundle *ArmoryBundle, armoryPK string, forceInstallation, allowPrompt bool, clientConfig ArmoryHTTPConfig, con *console.SliverClient) {
	installList := []string{}
	pendingPackages := make(map[string]string)

	for _, bundlePkgName := range bundle.Packages {
		packageInstallList, err := buildInstallListWithOptions(bundlePkgName, armoryPK, forceInstallation, allowPrompt, pendingPackages)
		if err != nil {
			if errors.Is(err, ErrPackageAlreadyInstalled) {
				con.PrintInfof("Package %s is already installed. Skipping...\n", bundlePkgName)
				continue
			} else {
				con.PrintErrorf("Error for package %s: %s\n", bundlePkgName, err)
				return
			}
		}
		for _, pkgID := range packageInstallList {
			if !slices.Contains(installList, pkgID) {
				installList = append(installList, pkgID)
			}
		}
	}

	for _, packageID := range installList {
		packageEntry := packageCacheLookupByID(packageID)
		if packageEntry == nil {
			con.PrintErrorf("The package cache is out of date. Please run armory refresh and try again.\n")
			return
		}
		if packageEntry.Pkg.IsAlias {
			err := installAliasPackage(packageEntry, false, clientConfig, con)
			if err != nil {
				con.PrintErrorf("Failed to install alias '%s': %s", packageEntry.Alias.CommandName, err)
				return
			}
		} else {
			err := installExtensionPackage(packageEntry, false, clientConfig, con)
			if err != nil {
				con.PrintErrorf("Failed to install extension '%s': %s", packageEntry.Extension.Name, err)
				return
			}
		}
	}
}

func getInstalledPackageNames() []string {
	packageNames := []string{}

	installedAliases := assets.GetInstalledAliasManifests()
	installedExtensions := assets.GetInstalledExtensionManifests()

	for _, aliasFileName := range installedAliases {
		alias := &alias.AliasManifest{}
		manifestData, err := os.ReadFile(aliasFileName)
		if err != nil {
			continue
		}
		err = json.Unmarshal(manifestData, alias)
		if err != nil {
			continue
		}
		if !slices.Contains(packageNames, alias.CommandName) {
			packageNames = append(packageNames, alias.CommandName)
		}
	}

	for _, extensionFileName := range installedExtensions {
		extension := &extensions.ExtensionManifest{}
		manifestData, err := os.ReadFile(extensionFileName)
		if err != nil {
			continue
		}
		err = json.Unmarshal(manifestData, extension)
		if err != nil {
			continue
		}
		if len(extension.ExtCommand) == 0 {
			extensionOld := &extensions.ExtensionManifest_{}
			// Some extension manifests are using an older version
			// To maintain compatibility with those extensions, we will
			// re-unmarshal the data as the older version
			err = json.Unmarshal(manifestData, extensionOld)
			if err != nil {
				continue
			}
			if !slices.Contains(packageNames, extensionOld.CommandName) {
				packageNames = append(packageNames, extensionOld.CommandName)
			}
		} else {
			for _, command := range extension.ExtCommand {
				if !slices.Contains(packageNames, command.CommandName) {
					packageNames = append(packageNames, command.CommandName)
				}
			}
		}
	}

	return packageNames
}

// This is a convenience function to get the names of the commands in the cache
func getCommandsInCache(armoryPK string) []string {
	commandNames := []string{}

	pkgCache.Range(func(key, value interface{}) bool {
		cacheEntry := value.(pkgCacheEntry)
		if cacheEntry.LastErr == nil {
			if armoryPK != "" && cacheEntry.ArmoryConfig.PublicKey != armoryPK {
				return true
			}
			if cacheEntry.Pkg.IsAlias {
				if cacheEntry.Alias.CommandName != "" && !slices.Contains(commandNames, cacheEntry.Alias.CommandName) {
					commandNames = append(commandNames, cacheEntry.Alias.CommandName)
				}
			} else {
				for _, command := range cacheEntry.Extension.ExtCommand {
					if command.CommandName != "" && !slices.Contains(commandNames, command.CommandName) {
						commandNames = append(commandNames, command.CommandName)
					}
				}
			}
		}
		return true
	})

	return commandNames
}

func packageMatchesInstallName(cacheEntry pkgCacheEntry, name string) bool {
	if cacheEntry.Pkg.IsAlias {
		return cacheEntry.Alias != nil && cacheEntry.Alias.CommandName == name
	}
	if cacheEntry.Extension == nil {
		return false
	}
	if cacheEntry.Pkg.CommandName == name || cacheEntry.Extension.PackageName == name {
		return true
	}
	for _, command := range cacheEntry.Extension.ExtCommand {
		if command.CommandName == name {
			return true
		}
	}
	return false
}

func getPackagesWithCommandName(name, armoryPK, minimumVersion string) []*pkgCacheEntry {
	packages := []*pkgCacheEntry{}

	pkgCache.Range(func(key, value interface{}) bool {
		cacheEntry := value.(pkgCacheEntry)
		if cacheEntry.LastErr != nil || !packageMatchesInstallName(cacheEntry, name) {
			return true
		}
		if armoryPK != "" && cacheEntry.ArmoryConfig.PublicKey != armoryPK {
			return true
		}

		packageVersion := ""
		if cacheEntry.Pkg.IsAlias {
			packageVersion = cacheEntry.Alias.Version
		} else {
			packageVersion = cacheEntry.Extension.Version
		}
		if minimumVersion == "" || packageVersion >= minimumVersion {
			packages = append(packages, &cacheEntry)
		}
		return true
	})

	return packages
}

func getPackageIDFromUser(name string, options map[string]string) string {
	selectedPackageKey := ""
	optionKeys := slices.Collect(maps.Keys(options))
	slices.Sort(optionKeys)
	// Add a cancel option
	optionKeys = append(optionKeys, doNotInstallOption)
	options[doNotInstallOption] = doNotInstallPackageName
	forms.Select(fmt.Sprintf("More than one package contains the command %s. Please choose an option from the list below:", name), optionKeys, &selectedPackageKey)
	selectedPackageID := options[selectedPackageKey]

	return selectedPackageID
}

func getPackageForCommand(name, armoryPK, minimumVersion string) (*pkgCacheEntry, error) {
	return resolvePackageForCommand(name, armoryPK, minimumVersion, true)
}

func resolvePackageForCommand(name, armoryPK, minimumVersion string, allowPrompt bool) (*pkgCacheEntry, error) {
	packagesWithCommand := getPackagesWithCommandName(name, armoryPK, minimumVersion)

	if len(packagesWithCommand) > 1 {
		if !allowPrompt {
			return nil, fmt.Errorf("multiple packages provide command %q; re-run with --armory to select one", name)
		}
		// Build an option map for the user to choose from (option -> pkgID)
		optionMap := make(map[string]string)
		for _, packageEntry := range packagesWithCommand {
			var optionName string
			if packageEntry.Pkg.IsAlias {
				optionName = fmt.Sprintf("Alias %s %s from armory %s (%s)",
					name,
					packageEntry.Alias.Version,
					packageEntry.ArmoryConfig.Name,
					packageEntry.Pkg.RepoURL,
				)
			} else {
				optionName = fmt.Sprintf("Extension %s %s from armory %s with command %s (%s)",
					packageEntry.Pkg.Name,
					packageEntry.Extension.Version,
					packageEntry.ArmoryConfig.Name,
					name,
					packageEntry.Pkg.RepoURL,
				)
			}
			optionMap[optionName] = packageEntry.ID
		}
		selectedPackageID := getPackageIDFromUser(name, optionMap)
		if selectedPackageID == doNotInstallPackageName {
			return nil, fmt.Errorf("user cancelled installation")
		}
		for _, packageEntry := range packagesWithCommand {
			if packageEntry.ID == selectedPackageID {
				return packageEntry, nil
			}
		}
	} else if len(packagesWithCommand) == 1 {
		return packagesWithCommand[0], nil
	}
	return nil, ErrPackageNotFound
}

func buildInstallList(name, armoryPK string, forceInstallation bool, pendingPackages map[string]string) ([]string, error) {
	return buildInstallListWithOptions(name, armoryPK, forceInstallation, true, pendingPackages)
}

func buildInstallListWithOptions(name, armoryPK string, forceInstallation, allowPrompt bool, pendingPackages map[string]string) ([]string, error) {
	packageInstallList := []string{}
	installedPackages := getInstalledPackageNames()

	/*
		Gather information about what we are working with

		Find all conflicts within aliases for a given name (or all names), same thing with extensions
		Then if there are aliases and extensions with a given name, make sure to note that for when we ask the user what to do
	*/
	var requestedPackageList []string
	if name == "all" {
		requestedPackageList = []string{}
		allCommands := getCommandsInCache(armoryPK)
		for _, cmdName := range allCommands {
			if !slices.Contains(installedPackages, cmdName) || forceInstallation {
				// Check to see if there is a package pending with that name
				if _, ok := pendingPackages[cmdName]; !ok {
					requestedPackageList = append(requestedPackageList, cmdName)
				}
			}
		}
	} else {
		if !slices.Contains(installedPackages, name) || forceInstallation {
			// Check to see if there is a package pending with that name
			if _, ok := pendingPackages[name]; !ok {
				requestedPackageList = []string{name}
			}
		} else {
			return nil, ErrPackageAlreadyInstalled
		}
	}

	for _, packageName := range requestedPackageList {
		if _, ok := pendingPackages[packageName]; ok {
			// We are already going to install a package with this name, so do not try to resolve it
			continue
		}
		packageEntry, err := resolvePackageForCommand(packageName, armoryPK, "", allowPrompt)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(packageInstallList, packageEntry.ID) {
			packageInstallList = append(packageInstallList, packageEntry.ID)
			pendingPackages[packageName] = packageEntry.ID
		}

		if !packageEntry.Pkg.IsAlias {
			dependencies := make(map[string]*pkgCacheEntry)
			err = resolveExtensionPackageDependencies(packageEntry, dependencies, pendingPackages, allowPrompt)
			if err != nil {
				return nil, err
			}
			for pkgName, packageEntry := range dependencies {
				if !slices.Contains(packageInstallList, packageEntry.ID) {
					packageInstallList = append(packageInstallList, packageEntry.ID)
				}
				if _, ok := pendingPackages[pkgName]; !ok {
					pendingPackages[pkgName] = packageEntry.ID
				}
			}
		}
	}

	return packageInstallList, nil
}

func installPackageByName(name, armoryPK string, forceInstallation, promptToOverwrite, allowPrompt bool, clientConfig ArmoryHTTPConfig, con *console.SliverClient) error {
	pendingPackages := make(map[string]string)
	packageInstallList, err := buildInstallListWithOptions(name, armoryPK, forceInstallation, allowPrompt, pendingPackages)
	if err != nil {
		return err
	}
	if len(packageInstallList) == 0 && name == "all" {
		availableCommands := getCommandsInCache(armoryPK)
		if len(availableCommands) == 0 {
			con.PrintInfof("No packages or bundles found\n")
		} else {
			con.PrintInfof("All available packages are already installed\n")
		}
		return nil
	}
	if len(packageInstallList) > 0 {
		for _, packageID := range packageInstallList {
			entry := packageCacheLookupByID(packageID)
			if entry == nil {
				return errors.New("cache consistency error - please refresh the cache and try again")
			}
			if entry.Pkg.IsAlias {
				err := installAliasPackage(entry, promptToOverwrite, clientConfig, con)
				if err != nil {
					return fmt.Errorf("failed to install alias '%s': %s", entry.Alias.CommandName, err)
				}
			} else {
				err := installExtensionPackage(entry, promptToOverwrite, clientConfig, con)
				if err != nil {
					return fmt.Errorf("failed to install extension '%s': %s", entry.Extension.Name, err)
				}
			}
		}
	} else {
		return ErrPackageNotFound
	}

	if name == "all" {
		con.Printf("\n")
		con.PrintSuccessf("Operation complete\n")
	}

	return nil
}

func armoryInstallOptions(armoryPK, armoryName string) []forms.ArmoryInstallOption {
	options := []forms.ArmoryInstallOption{}
	seen := make(map[string]bool)
	packageCount := 0

	pkgCache.Range(func(key, value interface{}) bool {
		cacheEntry, ok := value.(pkgCacheEntry)
		if !ok {
			return true
		}
		if cacheEntry.LastErr != nil {
			return true
		}
		if armoryPK != "" && cacheEntry.ArmoryConfig.PublicKey != armoryPK {
			return true
		}

		if cacheEntry.Pkg.IsAlias {
			name := cacheEntry.Alias.CommandName
			if name == "" {
				return true
			}
			if seen[name] {
				return true
			}
			label := formatArmoryInstallLabel("alias", name, cacheEntry.Alias.Help)
			options = append(options, forms.ArmoryInstallOption{
				Value: name,
				Label: label,
			})
			seen[name] = true
			packageCount++
			return true
		}

		for _, command := range cacheEntry.Extension.ExtCommand {
			name := command.CommandName
			if name == "" {
				continue
			}
			if seen[name] {
				continue
			}
			label := formatArmoryInstallLabel("extension", name, command.Help)
			options = append(options, forms.ArmoryInstallOption{
				Value: name,
				Label: label,
			})
			seen[name] = true
			packageCount++
		}

		return true
	})

	for _, bundle := range bundlesInCache() {
		if bundle.Name == "" {
			continue
		}
		if armoryName != "" && bundle.ArmoryName != armoryName {
			continue
		}
		if seen[bundle.Name] {
			continue
		}
		label := fmt.Sprintf("bundle: %s (%d packages)", bundle.Name, len(bundle.Packages))
		options = append(options, forms.ArmoryInstallOption{
			Value: bundle.Name,
			Label: label,
		})
		seen[bundle.Name] = true
	}

	if len(options) == 0 {
		return options
	}

	sort.Slice(options, func(i, j int) bool {
		return options[i].Label < options[j].Label
	})

	if packageCount > 0 {
		options = append([]forms.ArmoryInstallOption{
			{
				Value: "all",
				Label: "all packages (aliases + extensions)",
			},
		}, options...)
	}

	return options
}

func formatArmoryInstallLabel(kind, name, help string) string {
	help = strings.TrimSpace(help)
	if help == "" {
		return fmt.Sprintf("%s: %s", kind, name)
	}
	help = strings.Join(strings.Fields(help), " ")
	return fmt.Sprintf("%s: %s - %s", kind, name, help)
}

func installAliasPackage(entry *pkgCacheEntry, promptToOverwrite bool, clientConfig ArmoryHTTPConfig, con *console.SliverClient) error {
	if entry == nil {
		return errors.New("package not found")
	}
	if !entry.Pkg.IsAlias {
		return errors.New("package is not an alias")
	}
	repoURL, err := url.Parse(entry.RepoURL)
	if err != nil {
		return err
	}

	con.PrintInfof("Downloading alias ...")

	var sig *minisign.Signature
	var tarGz []byte
	if pkgParser, ok := pkgParsers[repoURL.Hostname()]; ok {
		sig, tarGz, err = pkgParser(entry.ArmoryConfig, &entry.Pkg, false, clientConfig)
	} else {
		sig, tarGz, err = DefaultArmoryPkgParser(entry.ArmoryConfig, &entry.Pkg, false, clientConfig)
	}
	if err != nil {
		return err
	}

	var publicKey minisign.PublicKey
	publicKey.UnmarshalText([]byte(entry.Pkg.PublicKey))
	rawSig, _ := sig.MarshalText()
	valid := minisign.Verify(publicKey, tarGz, []byte(rawSig))
	if !valid {
		return errors.New("signature verification failed")
	}

	tmpFileName, err := writeArmoryTempFile(tarGz)
	if err != nil {
		return err
	}
	defer os.Remove(tmpFileName)

	con.Printf(console.Clearln + "\r") // Clear the line

	installPath := alias.InstallFromFile(tmpFileName, entry.Alias.CommandName, promptToOverwrite, con)
	if installPath == nil {
		return errors.New("failed to install alias")
	}

	menuCmd := con.App.Menu(constants.ImplantMenu).Root()

	_, err = alias.LoadAlias(filepath.Join(*installPath, alias.ManifestFileName), menuCmd, con)
	if err != nil {
		return err
	}
	return nil
}

const maxDepDepth = 10 // Arbitrary recursive limit for dependencies

func resolveExtensionPackageDependencies(pkg *pkgCacheEntry, deps map[string]*pkgCacheEntry, pendingPackages map[string]string, allowPrompt bool) error {
	for _, multiExt := range pkg.Extension.ExtCommand {
		if multiExt.DependsOn == "" {
			continue // Avoid adding empty dependency
		}

		if multiExt.DependsOn == pkg.Extension.Name {
			continue // Avoid infinite loop of something that depends on itself
		}
		// We also need to look out for circular dependencies, so if we've already
		// seen this dependency, we stop resolving
		if _, ok := deps[multiExt.DependsOn]; ok {
			continue // Already resolved
		}
		// Check to make sure we are not already going to install a package with this name
		if _, ok := pendingPackages[multiExt.DependsOn]; ok {
			continue
		}
		if maxDepDepth < len(deps) {
			continue
		}
		// Figure out what package we need for the dependency
		dependencyEntry, err := resolvePackageForCommand(multiExt.DependsOn, "", "", allowPrompt)
		if err != nil {
			return fmt.Errorf("could not resolve dependency %s for %s: %s", multiExt.DependsOn, pkg.Extension.Name, err)
		}
		deps[multiExt.DependsOn] = dependencyEntry
		err = resolveExtensionPackageDependencies(dependencyEntry, deps, pendingPackages, allowPrompt)
		if err != nil {
			return err
		}
	}
	return nil
}

func installExtensionPackage(entry *pkgCacheEntry, promptToOverwrite bool, clientConfig ArmoryHTTPConfig, con *console.SliverClient) error {
	if entry == nil {
		return errors.New("package not found")
	}
	repoURL, err := url.Parse(entry.RepoURL)
	if err != nil {
		return err
	}

	con.PrintInfof("Downloading extension ...")

	var sig *minisign.Signature
	var tarGz []byte
	if pkgParser, ok := pkgParsers[repoURL.Hostname()]; ok {
		sig, tarGz, err = pkgParser(entry.ArmoryConfig, &entry.Pkg, false, clientConfig)
	} else {
		sig, tarGz, err = DefaultArmoryPkgParser(entry.ArmoryConfig, &entry.Pkg, false, clientConfig)
	}
	if err != nil {
		return err
	}

	var publicKey minisign.PublicKey
	publicKey.UnmarshalText([]byte(entry.Pkg.PublicKey))
	rawSig, _ := sig.MarshalText()
	valid := minisign.Verify(publicKey, tarGz, []byte(rawSig))
	if !valid {
		return errors.New("signature verification failed")
	}

	tmpFileName, err := writeArmoryTempFile(tarGz)
	if err != nil {
		return err
	}
	defer os.Remove(tmpFileName)

	con.Printf(console.Clearln + "\r") // Clear download message

	return extensions.InstallFromDir(tmpFileName, promptToOverwrite, con, true)
}

func writeArmoryTempFile(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("downloaded archive is empty")
	}
	tmpFile, err := os.CreateTemp("", "sliver-armory-")
	if err != nil {
		return "", err
	}
	tmpFileName := tmpFile.Name()
	for len(data) > 0 {
		n, err := tmpFile.Write(data)
		if err != nil {
			tmpFile.Close()
			os.Remove(tmpFileName)
			return "", err
		}
		data = data[n:]
	}
	if err := tmpFile.Sync(); err != nil {
		tmpFile.Close()
		os.Remove(tmpFileName)
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		os.Remove(tmpFileName)
		return "", err
	}
	return tmpFileName, nil
}
