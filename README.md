# qspiflashvolume

Expose a NOR flash chip as a UF2 drive for TinyGo. Copy `QSPIFLASH.UF2` off the drive to back up the chip; drop
it back on to restore.

```go
vol, err := qspiflashvolume.New(flash, size) // flash: ReadAt, WriteAt, EraseSector, each complete on return
msc.Port(vol)                                // machine/usb/msc
```

`vol.Status()` reports the write progress and `vol.Reset()` forgets it. `WriteAt` never returns an error for what is
written (TinyGo's `msc` would make the host eject the drive); a failure shows in `Status().Err`.

Example for the Wio Terminal: `cd examples/wio-terminal && tinygo build -target=wioterminal -o ../../build/qspiflash-volume.uf2 .`

BSD 3-Clause. See [LICENSE](LICENSE).
