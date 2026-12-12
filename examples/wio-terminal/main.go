// Exposes the external QSPI flash of the Wio Terminal as a UF2 drive. The work is done by
// package qspiflashvolume; this file is the board glue and the user interface.
//
//	Back up:  copy QSPIFLASH.UF2 off the drive.
//	Restore:  press button A for write mode, then drop that file on the drive.
//
// Button A on top of the board switches between read mode (a closed padlock, the default),
// where a dropped file is ignored and the lock turns red, and write mode (an open padlock),
// where it is written. While writing, or after a failure, A cancels and goes back to read
// mode. When a write is done the board resets, so the host reads the new content.
package main

import (
	"bytes"
	"machine"
	"machine/usb/msc"
	"sync/atomic"
	"time"

	"github.com/go-uesm/qspiflashvolume"

	"tinygo.org/x/drivers/flash"
	"tinygo.org/x/drivers/ili9341"
)

// flashDev makes flash.Device satisfy qspiflashvolume.Flash, whose calls must be complete when
// they return: flash.Device does not wait for the chip after an erase or a program.
type flashDev struct{ *flash.Device }

func (f flashDev) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.Device.WriteAt(p, off)
	if err == nil {
		err = f.Device.WaitUntilReady()
	}
	return n, err
}

func (f flashDev) EraseSector(n uint32) error {
	if err := f.Device.EraseSector(n); err != nil {
		return err
	}
	return f.Device.WaitUntilReady()
}

// readMode wraps the disk. In read mode every write is dropped; if it contains a UF2 block,
// refused is set so that the screen can tell the user. It never returns an error: TinyGo's
// msc would report "medium not present" and the host would eject the drive.
type readMode struct {
	*qspiflashvolume.Volume
	write, refused *atomic.Bool
}

func (r readMode) WriteAt(p []byte, off int64) (int, error) {
	if r.write.Load() {
		return r.Volume.WriteAt(p, off)
	}
	for i := 0; i+4 <= len(p); i += 512 {
		if bytes.HasPrefix(p[i:], []byte("UF2\n")) {
			r.refused.Store(true)
			break
		}
	}
	return len(p), nil
}

func newLCD() *ili9341.Device {
	machine.SPI3.Configure(machine.SPIConfig{
		SCK: machine.LCD_SCK_PIN, SDO: machine.LCD_SDO_PIN, SDI: machine.LCD_SDI_PIN, Frequency: 40000000,
	})
	bl := machine.LCD_BACKLIGHT
	bl.Configure(machine.PinConfig{Mode: machine.PinOutput})
	lcd := ili9341.NewSPI(machine.SPI3, machine.LCD_DC, machine.LCD_SS_PIN, machine.LCD_RESET)
	lcd.Configure(ili9341.Config{})
	bl.High()
	lcd.SetRotation(ili9341.Rotation270)
	return lcd
}

func main() {
	// TinyGo attaches the USB link before main, with the serial port only. If the host
	// enumerates before msc.Port runs, it never sees the drive. So detach until the disk is
	// registered, and attach again at the end: the host then enumerates once, with the drive.
	machine.USBDev.Detach()

	keyA := machine.WIO_KEY_A
	keyA.Configure(machine.PinConfig{Mode: machine.PinInputPullup})
	lcd := newLCD()
	scr := ui{lcd}
	halt := func(msg string) {
		scr.fatal(msg)
		select {}
	}

	qspi := flash.NewQSPI(
		machine.PIN_QSPI_CS, machine.PIN_QSPI_SCK,
		machine.PIN_QSPI_IO0, machine.PIN_QSPI_IO1, machine.PIN_QSPI_IO2, machine.PIN_QSPI_IO3,
	)
	// No Identifier: the driver then never writes the status registers.
	if err := qspi.Configure(&flash.DeviceConfig{}); err != nil {
		halt("QSPI init failed")
	}
	id, err := qspi.ReadJEDEC()
	if err != nil {
		halt("JEDEC read failed")
	}
	vol, err := qspiflashvolume.New(flashDev{qspi}, int64(1)<<id.Capacity)
	if err != nil {
		halt("Unsupported flash size")
	}

	var write, refused atomic.Bool // write mode, switched with button A; a drop was ignored
	p := msc.Port(readMode{vol, &write, &refused})
	p.SetVendorID("Seeed")
	p.SetProductID("Wio QSPI Volume")
	machine.USBDev.Attach()

	shown, lastPct, wasPushed := "", -1, false
	var doneAt time.Time
	for {
		st := vol.Status()
		failed := st.Err != nil
		writing := !failed && st.Done > 0 && st.Done < st.Total
		finished := !failed && st.Done == st.Total

		pushed := !keyA.Get()
		if pushed && !wasPushed {
			refused.Store(false)
			if failed || writing { // cancel
				write.Store(false)
				vol.Reset()
				st, failed, writing = vol.Status(), false, false
			} else {
				write.Store(!write.Load())
			}
		}
		wasPushed = pushed

		switch {
		case failed:
			if shown != "failed" {
				scr.failed()
				shown = "failed"
			}
		case writing:
			if shown != "writing" {
				scr.writing()
				shown, lastPct = "writing", -1
			}
			if pct := int(uint64(st.Done) * 100 / uint64(st.Total)); pct != lastPct {
				scr.bar(st.Done, st.Total)
				lastPct = pct
			}
		case finished:
			if shown != "done" {
				scr.done()
				shown, doneAt = "done", time.Now()
			}
			if time.Since(doneAt) > 3*time.Second {
				machine.CPUReset() // the host then reads the new content; back in read mode
			}
		case write.Load():
			if shown != "write" {
				scr.writeMode()
				shown = "write"
			}
		default:
			mode := "read"
			if refused.Load() {
				mode = "refused"
			}
			if shown != mode {
				scr.readMode(mode == "refused")
				shown = mode
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}
