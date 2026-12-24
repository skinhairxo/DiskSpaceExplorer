# Disk Space Explorer

A small Windows app that shows what is filling up your drive, biggest first.

- **Folders:** browse the drive with every folder and file sorted by size.
- **Biggest files:** the 500 largest files, filtered by type, name or age.
- **Usual suspects:** places that often use a lot of space, and how to clear each one safely.

Deleted items go to the Recycle Bin. Windows' own files and installed programs are locked. The app works offline and sends nothing from your PC.

## Download

Get the zip from the Releases page, extract it, and open `DiskSpaceExplorer.exe`. It needs 64-bit Windows 10 or 11, and there is nothing to install.

The app isn't signed, so Windows may show "Windows protected your PC". If you trust the source, click **More info**, then **Run anyway**.

## Build it yourself

With [Go](https://go.dev) 1.21 or newer, on Windows:

```
go test ./...
go build -trimpath -ldflags "-H windowsgui" -o DiskSpaceExplorer.exe .
```
