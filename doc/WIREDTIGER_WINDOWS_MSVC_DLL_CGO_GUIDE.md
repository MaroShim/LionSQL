# WiredTiger Windows MSVC Dynamic DLL Build & Go Cgo Linking Guide (`doc/WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.md`)

> - **Last Updated**: 2026-12-31 (`v0.99.2`)
> - **Korean Version**: [`WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.ko.md`](WIREDTIGER_WINDOWS_MSVC_DLL_CGO_GUIDE.ko.md)
> - **Core Axiom**: Compile external C libraries with their native compiler (MSVC) and native shell (PowerShell), then decouple strictly across a pure C ABI boundary before linking with Go Cgo (MinGW).

---

## 1. Background

LionSQL embeds **WiredTiger (v11.3.1)** via Cgo. On macOS and Linux, static linking (`libwiredtiger.a`) is straightforward. On **Windows x86-64**, three constraints collide:
1. Go Cgo on Windows requires MinGW-w64 GCC/ld, not MSVC (`cl.exe` / `link.exe`).
2. WiredTiger's Windows layer (`os_windows.c`, `os_windows.h`) depends directly on MSVC intrinsics (`_InterlockedCompareExchange64`, `_ReadWriteBarrier`, `YieldProcessor`, SEH) and cannot compile cleanly with MinGW GCC.
3. LionSQL ships as a single standalone binary (`[RULE:StaticBinary]`, Invariant 4) — users must not manually place DLLs on `%PATH%`.

---

## 2. Why Static MSVC `.lib` Fails with Go Cgo

Linking an MSVC static library (`.lib`) into Go Cgo (MinGW linker) fails with unresolved CRT symbols (`__chkstk`, `__security_cookie`, `__security_check_cookie`, `_vsnprintf`, `__acrt_iob_func`).

**Solution**: Compile **`wiredtiger.dll`** with MSVC static CRT (`/MT`) to encapsulate all MSVC runtime internals behind a pure C ABI boundary, then generate a GNU import library (`libwiredtiger.dll.a`) via MinGW `dlltool`.

---

## 3. Five Key Build Hurdles and Fixes

1. **MSVC `/MT` CRT encapsulation**: Build `wiredtiger.dll` with `/MT` so zero MSVC runtime DLLs are required at runtime.
2. **Ninja duplicate output rule (`multiple rules generate wiredtiger.lib`)**: Pass `-DENABLE_STATIC=0 -DENABLE_SHARED=1` to build only the shared DLL target.
3. **Disable `/WX` warning-as-error**: Pass `-DENABLE_STRICT=0 -Wno-dev` so newer Windows SDK headers do not abort compilation on minor warnings.
4. **Export public symbols via `.def` file**: Pass `-DCMAKE_SHARED_LINKER_FLAGS="/DEF:../cmake/configs/wiredtiger.def"` since WiredTiger omits `__declspec(dllexport)`.
5. **GNU import library bridge**: Run MinGW `dlltool` against `wiredtiger.def` and `wiredtiger.dll` to produce `libwiredtiger.dll.a` for `#cgo windows,amd64 LDFLAGS`.

---

## 4. Windows CI Lesson: Use Native PowerShell (`pwsh`) from Line 1

POSIX shell emulation (Git Bash) causes four recurring failures on Windows runners:
- Backslash escapes (`D:\a\_temp` parsed as ASCII bell `0x07`).
- CRLF line endings breaking multiline `\` commands.
- Exclusive file locking breaking `sed -i`.
- Extensionless `.exe` lookup failures from ad-hoc Python wrappers.

Use native `pwsh` for all Windows CI steps (`[RULE:PlatformPrimitives]`).

---

## 5. Self-Extracting Go Runtime Loader

1. `dll_embed_windows.go` (`//go:build windows && cgo && wiredtiger`) embeds `lib/windows_amd64/wiredtiger.dll` via `//go:embed`.
2. `dll_loader_windows.go` (`EnsureWiredTigerDLL()`, called via `sync.Once` in `init()`) checks the executable dir, current dir, and `%LOCALAPPDATA%\LionSQL\bin\wiredtiger.dll`.
3. If missing, it writes the embedded DLL to a temp file and atomically renames it (`[RULE:AtomicSaves]`), then registers the directory via `kernel32.SetDllDirectoryW`.

No registry changes, no global `%PATH%` mutation, and non-WiredTiger builds use a stub file with zero bloat.

---

## 6. Windows Cgo Porting Checklist

1. Write Windows CI strictly in native `pwsh`.
2. Compile MSVC-targeted C/C++ libraries with `cl.exe`, not MinGW.
3. Isolate MSVC CRT inside a `/MT` DLL rather than linking `.lib` directly.
4. Generate `lib<name>.dll.a` with `dlltool` for Go Cgo linking.
5. Use CMake + Ninja with an explicit toolchain file and `-DENABLE_STRICT=0`.
6. Embed and atomically self-extract the DLL with `//go:embed` + `SetDllDirectoryW`.
