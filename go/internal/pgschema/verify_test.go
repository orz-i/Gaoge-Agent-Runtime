package pgschema

import "testing"

// Exercise unavailable index states without modifying PostgreSQL system catalogs.
func TestNativeScopeIndexUsability(t *testing.T) {
	for _, v := range []nativeKey{{Ready: true, Live: true}, {Valid: true, Live: true}, {Valid: true, Ready: true}, {Valid: true, Ready: true, Live: true, Options: 1}} {
		if v.usable() {
			t.Errorf("unusable index admitted: %+v", v)
		}
	}
}
