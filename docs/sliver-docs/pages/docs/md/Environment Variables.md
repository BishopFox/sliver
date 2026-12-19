### Assets

- `SLIVER_ROOT_DIR` sets the server data directory. The default is `~/.sliver/`.
- `SLIVER_CLIENT_ROOT_DIR` independently sets the client data directory for settings, profiles, and [client logs](/docs?name=Troubleshooting#client-logs). The default is `~/.sliver-client/`.

### Updates

- `SLIVER_NO_UPDATE_CHECK` - If set to any non-blank value, never check for updates

### Generate

#### Override All CC

- `SLIVER_CC_64` - Override all paths to 64 bit cross compiler
- `SLIVER_CC_32` - Override all paths to 32 bit cross compiler

#### Override Platform CC

- `SLIVER_WINDOWS_CC_64` - Override path to Windows 64 bit cross compiler
- `SLIVER_LINUX_CC_64` - Override path to Linux 64 bit cross compiler
- `SLIVER_DARWIN_CC_64` - Override path to MacOS 64 bit cross compiler
- `SLIVER_WINDOWS_CC_32` - Override path to Windows 32 bit cross compiler
- `SLIVER_LINUX_CC_32` - Override path to Linux 32 bit cross compiler

#### Override All CXX

- `SLIVER_CXX_64` - Override all paths to 64 bit cross compiler
- `SLIVER_CXX_32` - Override all paths to 32 bit cross compiler

#### Override Platform CXX

- `SLIVER_WINDOWS_CXX_64` - Override path to Windows 64 bit cross compiler
- `SLIVER_LINUX_CXX_64` - Override path to Linux 64 bit cross compiler
- `SLIVER_DARWIN_CXX_64` - Override path to MacOS 64 bit cross compiler
- `SLIVER_WINDOWS_CXX_32` - Override path to Windows 32 bit cross compiler
- `SLIVER_LINUX_CXX_32` - Override path to Linux 32 bit cross compiler
