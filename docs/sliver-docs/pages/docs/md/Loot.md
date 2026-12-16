The server stores files and their metadata separately from credential records. In multiplayer mode, operators with full permissions share the file store. Restricted builder and crackstation roles do not grant access to it. See `loot --help` for a complete list of sub-commands.

### Adding Loot

You can add loot to the loot store several different ways:

- The `loot remote` command can be used to pull a file directly from a remote system to the loot store (requires an active session).
- The `loot local` command can be used to add files from the operator's local machine to the loot store.
- Several commands (e.g. `sideload`, and `execute-assembly`) have the `--loot` flag, which can be used to save the output of the command to the loot store.

### Fetching Loot

To fetch (i.e., look at) a piece of loot use the `loot fetch` command, it will present an interactive menu for you to select from. Textual loot will be displayed directly, file loot can be saved to a local file.

### Remove Loot

When processing `loot rm`, the local storage backend attempts to delete the file and then removes its database record. If file deletion fails, the server logs the error and returns the database result. A successful response alone cannot confirm deletion from disk. Removing a file leaves separate credential records and previously downloaded copies untouched.
