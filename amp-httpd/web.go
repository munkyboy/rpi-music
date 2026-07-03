package main

import (
	"fmt"
	"net/http"
	"os/exec"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

// NewWeb builds the Echo server exposing the amp's HTTP API: per-zone
// power/volume/source endpoints under /zones/:id, plus whole-amp power
// control under /power.
func NewWeb(amp *Amp) *echo.Echo {
	e := echo.New()
	e.Use(middleware.Logger())
	e.Use(middleware.Recover())
	zones := e.Group("/zones")
	zones.Use(setZone)
	zones.GET("/:id/power", handleGetZonePower(amp))
	zones.PUT("/:id/power", handleSetZonePower(amp))
	zones.GET("/:id/volume", handleGetVolume(amp))
	zones.PUT("/:id/volume", handleSetZoneVolume(amp))
	zones.GET("/:id/source", handleGetSource(amp))
	zones.PUT("/:id/source", handleSetZoneSource(amp))

	e.GET("/power", handleGetAmpPower(amp))
	e.PUT("/power", handleSetAmpPower(amp))
	return e
}

type zone struct {
	ID     uint `param:"id"`
	Power  bool `form:"power"`
	Volume uint `form:"volume"`
	Source uint `form:"source"`
}

// setZone is middleware that binds the request's path and form parameters
// into a zone value and stores it in the context under the "zone" key for
// downstream handlers to read.
func setZone(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		z := zone{}
		if err := c.Bind(&z); err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		c.Set("zone", z)
		return next(c)
	}
}

// handleGetZonePower returns the power state ("true"/"false") of a zone.
// If the amp is off it reports "false" rather than erroring.
func handleGetZonePower(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		z, _ := c.Get("zone").(zone)
		v, err := amp.GetPower(z.ID)
		if _, ok := err.(*AmpOffError); ok {
			return c.String(http.StatusOK, "false\n")
		} else if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		return c.String(http.StatusOK, fmt.Sprintf("%t\n", v))
	}
}

// handleSetZonePower sets a zone's power state from the bound zone's Power
// field. Commands sent while the amp is off are silently ignored.
func handleSetZonePower(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		z, _ := c.Get("zone").(zone)
		if err := ignoreAmpOff(amp.SetPower(z.ID, z.Power)); err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		return c.String(http.StatusOK, "ok\n")
	}
}

// handleGetVolume returns a zone's current volume level. If the amp is off
// it reports "0" rather than erroring.
func handleGetVolume(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		z, _ := c.Get("zone").(zone)
		v, err := amp.GetVolume(z.ID)
		if _, ok := err.(*AmpOffError); ok {
			return c.String(http.StatusOK, "0\n")
		} else if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		return c.String(http.StatusOK, fmt.Sprintf("%d\n", v))
	}
}

// handleSetZoneVolume sets a zone's volume from the bound zone's Volume
// field. Commands sent while the amp is off are silently ignored.
func handleSetZoneVolume(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		z, _ := c.Get("zone").(zone)
		if err := ignoreAmpOff(amp.SetVolume(z.ID, z.Volume)); err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		return c.String(http.StatusOK, "ok\n")
	}
}

// handleGetSource returns the input source currently selected for a zone.
// If the amp is off it reports "1" rather than erroring.
func handleGetSource(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		z, _ := c.Get("zone").(zone)
		v, err := amp.GetSource(z.ID)
		if _, ok := err.(*AmpOffError); ok {
			return c.String(http.StatusOK, "1\n")
		} else if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		return c.String(http.StatusOK, fmt.Sprintf("%d\n", v))
	}
}

// handleSetZoneSource sets a zone's input source from the bound zone's
// Source field. Commands sent while the amp is off are silently ignored.
func handleSetZoneSource(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		z, _ := c.Get("zone").(zone)
		if err := ignoreAmpOff(amp.SetSource(z.ID, z.Source)); err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		return c.String(http.StatusOK, "ok\n")
	}
}

// handleGetAmpPower reports whether the amp is powered on ("true"/"false")
// by probing a single zone as a proxy for overall reachability.
func handleGetAmpPower(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		// get power of zone 11 as a proxy for the amp being reachable
		_, err := amp.GetPower(11)
		if _, ok := err.(*AmpOffError); ok {
			return c.String(http.StatusOK, "false\n")
		} else if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		return c.String(http.StatusOK, "true\n")
	}
}

// handleSetAmpPower powers the amp on or off by shelling out to the `amp`
// helper. It expects a "power" form value of "1" (on) or "0" (off), then
// issues a throwaway command to flush the serial device's initial prompt.
func handleSetAmpPower(amp *Amp) echo.HandlerFunc {
	return func(c echo.Context) error {
		power := c.FormValue("power")
		cmd := exec.Command("/usr/local/bin/amp")
		if power == "0" {
			cmd.Args = append(cmd.Args, "off")
		} else if power == "1" {
			cmd.Args = append(cmd.Args, "on")
		} else {
			return echo.NewHTTPError(http.StatusBadRequest, "expecting power value of `0` or `1`")
		}
		if err := cmd.Run(); err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
		}
		// This toggled amp power outside the serial layer, so drop any cached
		// state; the next read will re-query the amp.
		amp.InvalidateCache()
		// run an arbitrary command to flush the initial prompt from the serial device
		amp.GetPower(11)
		return c.String(http.StatusOK, "ok\n")
	}
}

// ignoreAmpOff treats an *AmpOffError as a non-error (nil), passing any
// other error through unchanged. Used by setter handlers so writes issued
// while the amp is off succeed silently.
func ignoreAmpOff(err error) error {
	if _, ok := err.(*AmpOffError); ok {
		return nil
	}
	return err
}