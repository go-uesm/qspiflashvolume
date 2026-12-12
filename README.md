# qspiflashvolume

Expose a NOR flash chip as a UF2 drive for TinyGo. Copy `QSPIFLASH.UF2` off the drive to back up the chip; drop
it back on to restore.

```go
vol, err := qspiflashvolume.New(flash, size) // flash: ReadAt, WriteAt, EraseSector, each complete on return
msc.Port(vol)                                // machine/usb/msc
```

`vol.Status()` reports the write progress and `vol.Reset()` forgets it. `WriteAt` never returns an error for what is
written (TinyGo's `msc` would make the host eject the drive); a failure shows in `Status().Err`.

## Wio Terminal example

Flash `qspiflash-volume.uf2` from the [releases](https://github.com/go-uesm/qspiflashvolume/releases) (or build it:
`cd examples/wio-terminal && tinygo build -target=wioterminal -o qspiflash-volume.uf2 .`) by copying it to the
bootloader drive (slide the power switch down twice quickly).

The drive is **locked for writing by default**: a closed padlock on the screen, and any file you drop is ignored
(the padlock turns red).

- **Back up:** copy `QSPIFLASH.UF2` off the drive.
- **Restore:** press button A (the padlock opens and turns orange), then drop `QSPIFLASH.UF2` on the drive. A bar
  shows the progress; when it is done the board resets and the drive is locked again. Do not press A while
  writing: it cancels.

BSD 3-Clause. See [LICENSE](LICENSE).
