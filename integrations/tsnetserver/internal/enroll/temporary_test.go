package enroll

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestPrivateServiceTemporaryClassification(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	for _, row := range []struct {
		code   int
		header string
		wait   time.Duration
	}{
		{503, "", 0}, {408, "", 0}, {500, "2", 2 * time.Second}, {504, "", 0}, {502, "", 0},
		{429, "", time.Minute}, {429, "120", 2 * time.Minute}, {429, now.Add(3 * time.Minute).Format(http.TimeFormat), 3 * time.Minute},
		{401, "", -1}, {403, "2", -1}, {302, "", -1}, {200, "", -1}, {503, "garbage", -1}, {503, "99999999", -1},
	} {
		var temp *Temporary
		err := unavailable(row.code, row.header, now)
		if !errors.Is(err, ErrJoin) || errors.As(err, &temp) != (row.wait >= 0) || temp != nil && temp.After != row.wait || err.Error() != ErrJoin.Error() {
			t.Fatal("unexpected retry evidence", row)
		}
	}
}
