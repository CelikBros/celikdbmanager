package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The drivers' answer marks the one form field the driver declares as the
// database the connection signs in to (engine.Field.Database), and no other:
// the screens learn from it whether a connection signs in to a database of its
// own, without naming an engine.
func TestFormMarksTheDatabaseField(t *testing.T) {
	e := newEnv(t, nil)
	e.setUp()
	res := e.do("GET", "/api/v1/drivers", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("drivers: %d %s", res.Code, res.Body.String())
	}
	var drivers []struct {
		Form []map[string]json.RawMessage `json:"form"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &drivers); err != nil || len(drivers) != 1 {
		t.Fatalf("drivers: %v %s", err, res.Body.String())
	}
	marked := 0
	for _, f := range drivers[0].Form {
		var key string
		_ = json.Unmarshal(f["key"], &key)
		raw, has := f["database"]
		if key == "database" {
			if !has || string(raw) != "true" {
				t.Errorf("the database field is not marked: %s", raw)
			}
			marked++
			continue
		}
		if has {
			t.Errorf("the field %q carries %q: only the database field is marked", key, raw)
		}
	}
	if marked != 1 {
		t.Errorf("%d fields named database", marked)
	}
}
