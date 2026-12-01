// SPDX-License-Identifier: GPL-2.0-only
//
// Copyright (c) 2018 Red Hat, Inc.
// Copyright (c) 2026 go-ipcalc contributors
//
// This program is free software; you can redistribute it and/or modify
// it under the terms of the GNU General Public License, version 2,
// as published by the Free Software Foundation.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.

package ipcalc

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/oschwald/maxminddb-golang/v2"
)

// The database locations can be overridden at build time with
// -ldflags "-X gitlab.com/ipcalc/go-ipcalc/internal/ipcalc.countryDB=...", as
// the C build does with its maxminddb_location_* options.
var (
	countryDB = "/usr/share/GeoIP/dbip-country-lite.mmdb"
	cityDB    = "/usr/share/GeoIP/dbip-city-lite.mmdb"
	asnDB     = "/usr/share/GeoIP/dbip-asn-lite.mmdb"
)

type geoInfo struct {
	continent, country, ccode, city, postalCode, coord string
	accuracyRadius, timeZone, asn, asOrg               string
	asNetwork, network                                 string
}

// path walks nested maps of a decoded record
func path(rec any, keys ...string) any {
	for _, k := range keys {
		m, ok := rec.(map[string]any)
		if !ok {
			return nil
		}
		rec = m[k]
	}
	return rec
}

func getString(rec any, keys ...string) string {
	s, _ := path(rec, keys...).(string)
	return s
}

func getUnsigned(rec any, keys ...string) string {
	if v, ok := path(rec, keys...).(uint64); ok {
		return strconv.FormatUint(v, 10)
	}
	return ""
}

// lookupRecord finds the record of ip when it covers the whole network
// ip/prefix, and the prefix of its network
func lookupRecord(file string, ip netip.Addr, prefix int) (any, int, bool) {
	db, err := maxminddb.Open(file)
	if err != nil {
		return nil, 0, false
	}
	defer func() { _ = db.Close() }()

	if ip.Is6() && db.Metadata.IPVersion == 4 {
		return nil, 0, false
	}
	res := db.Lookup(ip)
	if res.Err() != nil || !res.Found() {
		return nil, 0, false
	}
	recPrefix := res.Prefix().Bits()
	if ip.Is4() && !res.Prefix().Addr().Is4() {
		// network wider than the IPv4 subtree
		recPrefix = 0
	}
	if prefix < recPrefix {
		return nil, 0, false
	}
	var rec any
	if res.Decode(&rec) != nil {
		return nil, 0, false
	}
	return rec, recPrefix, true
}

// recordNetwork is the network ip/prefix in CIDR notation
func recordNetwork(ipStr string, prefix int) string {
	var addr netip.Addr
	var ok bool
	if strings.Contains(ipStr, ":") {
		addr, ok = parseIPv6Strict(ipStr)
	} else {
		addr, ok = parseIPv4Strict(ipStr)
	}
	if !ok {
		return ""
	}
	p, err := addr.Prefix(prefix)
	if err != nil {
		return ""
	}
	a := p.Addr()
	if a.Is6() {
		return fmt.Sprintf("%s/%d", ntop6(a.As16()), prefix)
	}
	return fmt.Sprintf("%s/%d", a, prefix)
}

// geoLookup fills the geo values; a missing database or record is not an
// error: the values it would provide stay empty.
func (ap *app) geoLookup(ipStr string, prefix int) geoInfo {
	var geo geoInfo
	var ip netip.Addr
	var ok bool
	v6 := strings.Contains(ipStr, ":")
	if v6 {
		ip, ok = parseIPv6Strict(ipStr)
	} else {
		ip, ok = parseIPv4Strict(ipStr)
	}
	if !ok {
		return geo
	}

	found := false
	networkPrefix := 0

	if rec, rp, ok := lookupRecord(ap.countryDB, ip, prefix); ok {
		found = true
		networkPrefix = rp
		geo.continent = getString(rec, "continent", "names", "en")
		for _, key := range []string{"country", "represented_country", "registered_country"} {
			if geo.country != "" || geo.ccode != "" {
				break
			}
			geo.country = getString(rec, key, "names", "en")
			geo.ccode = getString(rec, key, "iso_code")
		}
	}
	if rec, rp, ok := lookupRecord(ap.cityDB, ip, prefix); ok {
		found = true
		if rp > networkPrefix {
			networkPrefix = rp
		}
		geo.city = getString(rec, "city", "names", "en")
		geo.postalCode = getString(rec, "postal", "code")
		lat, ok1 := path(rec, "location", "latitude").(float64)
		lon, ok2 := path(rec, "location", "longitude").(float64)
		if ok1 && ok2 {
			geo.coord = fmt.Sprintf("%f,%f", lat, lon)
		}
		geo.accuracyRadius = getUnsigned(rec, "location", "accuracy_radius")
		geo.timeZone = getString(rec, "location", "time_zone")
	}
	if rec, rp, ok := lookupRecord(ap.asnDB, ip, prefix); ok {
		found = true
		if rp > networkPrefix {
			networkPrefix = rp
		}
		geo.asn = getUnsigned(rec, "autonomous_system_number")
		geo.asOrg = getString(rec, "autonomous_system_organization")
		geo.asNetwork = recordNetwork(ipStr, rp)
	}
	if found {
		geo.network = recordNetwork(ipStr, networkPrefix)
	}
	return geo
}
