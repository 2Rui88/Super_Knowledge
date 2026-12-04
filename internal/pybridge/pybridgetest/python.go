package pybridgetest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// FAKE_PYTHON_MODE ends a run of the fake interpreter the way a failure would. Unset, every
// call succeeds.
const modeVariable = "FAKE_PYTHON_MODE"

// FAKE_PYTHON_OUTPUT names a file the fake converter writes out as its result.
const outputVariable = "FAKE_PYTHON_OUTPUT"

// How a run of the fake interpreter ends.
const (
	ModeNormal      = ""            // succeed
	ModeInvalid     = "invalid"     // exit 1: the document is rejected
	ModeUnavailable = "unavailable" // exit 2: a dependency is missing
	ModeFailed      = "failed"      // exit 3: the conversion failed
	ModeCrash       = "crash"       // exit 4: an internal error
	ModeGarbage     = "garbage"     // exit 0 with something that is not a DOCX
)

const windowsScript = `@echo off
findstr "^" >nul
rem %1=-B %2=-m %3=package %4=mode %5=argument
if "%FAKE_PYTHON_MODE%"=="unavailable" (echo dependency_unavailable: pymupdf is not installed 1>&2 & exit /b 2)
if "%FAKE_PYTHON_MODE%"=="nomodule" (echo python.exe: No module named docreader 1>&2 & exit /b 1)
if "%FAKE_PYTHON_MODE%"=="crash" (echo internal_error: boom 1>&2 & exit /b 4)
if "%FAKE_PYTHON_MODE%"=="invalid" (echo invalid_document: not a Word 97 file 1>&2 & exit /b 1)
if "%FAKE_PYTHON_MODE%"=="failed" (echo conversion_failed: LibreOffice did not produce a DOCX 1>&2 & exit /b 3)
rem A hang must not start another program: on Windows that program would inherit the output pipes.
if "%FAKE_PYTHON_MODE%"=="hang" for /l %%i in (1,1,2000000) do @echo %%i>nul
if "%3"=="converter" (
  if "%FAKE_PYTHON_MODE%"=="garbage" (echo not a zip & exit /b 0)
  type "%FAKE_PYTHON_OUTPUT%"
  exit /b 0
)
if "%4"=="word" (echo {"version":"word-units-v1","property_title":"budget=%5","units":[]} & exit /b 0)
if "%4"=="word-table" (echo {"version":"word-table-v1","table_id":%5,"n_header":0,"cells":[]} & exit /b 0)
if "%4"=="pdf-page" (echo {"version":"pdf-pages-v1","pages":3,"blocks":[],"assets":[]} & exit /b 0)
if "%4"=="pdf-preview" (echo PREVIEW & exit /b 0)
if "%4"=="xlsx" (echo {"version":"excel-records-v1","records":[]} & exit /b 0)
if "%4"=="xls" (echo {"version":"excel-records-v1","records":[]} & exit /b 0)
echo invalid_request: unknown mode %4 1>&2
exit /b 1
`

const unixScript = `#!/bin/sh
cat > /dev/null
case "$FAKE_PYTHON_MODE" in
  unavailable) echo "dependency_unavailable: pymupdf is not installed" >&2; exit 2;;
  nomodule) echo "python: No module named docreader" >&2; exit 1;;
  crash) echo "internal_error: boom" >&2; exit 4;;
  invalid) echo "invalid_document: not a Word 97 file" >&2; exit 1;;
  failed) echo "conversion_failed: LibreOffice did not produce a DOCX" >&2; exit 3;;
  hang) sleep 30;;
esac
if [ "$3" = converter ]; then
  if [ "$FAKE_PYTHON_MODE" = garbage ]; then echo "not a zip"; else cat "$FAKE_PYTHON_OUTPUT"; fi
  exit 0
fi
case "$4" in
  word) echo "{\"version\":\"word-units-v1\",\"property_title\":\"budget=$5\",\"units\":[]}";;
  word-table) echo "{\"version\":\"word-table-v1\",\"table_id\":$5,\"n_header\":0,\"cells\":[]}";;
  pdf-page) echo "{\"version\":\"pdf-pages-v1\",\"pages\":3,\"blocks\":[],\"assets\":[]}";;
  pdf-preview) echo "PREVIEW";;
  xlsx|xls) echo "{\"version\":\"excel-records-v1\",\"records\":[]}";;
  *) echo "invalid_request: unknown mode $4" >&2; exit 1;;
esac
`

// Python installs an interpreter that answers like the docreader and converter command lines:
// it reads the package name and mode from its arguments and returns what each command returns.
// The returned path is the interpreter.
func Python(t testing.TB) string {
	t.Helper()
	name, script := "python", unixScript
	if runtime.GOOS == "windows" {
		name, script = "python.cmd", windowsScript
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// SetMode makes every later run of the fake interpreter end the given way.
func SetMode(t testing.TB, mode string) {
	t.Helper()
	t.Setenv(modeVariable, mode)
}

// SetOutput names the file the fake converter returns as its result.
func SetOutput(t testing.TB, path string) {
	t.Helper()
	t.Setenv(outputVariable, path)
}
