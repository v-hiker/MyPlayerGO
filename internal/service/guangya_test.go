package service

import (
	"strings"
	"testing"

	"github.com/WhiteBr1ck/MyPlayerGO/internal/drives"
)

func TestGuangyaSignIn(t *testing.T) {
	k, ok := drives.KindByID("guangyapan")
	if !ok || drives.Offered(k.Driver) || drives.Slug(k.Driver) != k.ID {
		t.Fatal("drives added by the form before keep their kind")
	}
	if storedSignIn := (storedSignIn{Access: "a"}).addition(k); storedSignIn != nil {
		t.Fatal(storedSignIn)
	}
	id := strings.Repeat("0a", 16)
	got := storedSignIn{Access: "a", Refresh: "r", Device: "wdi10." + id + "sig"}.addition(k)
	if got["refresh_token"] != "r" || got["access_token"] != "a" || got["device_id"] != id || got["device_sign"] != "wdi10."+id+"sig" || got["client_id"] != k.ClientID {
		t.Fatal(got)
	}
	if _, has := (storedSignIn{Refresh: "r", Device: "wdi10.short"}).addition(k)["device_id"]; has {
		t.Fatal("a device of another form")
	}
	if s := storedScript(k); !strings.Contains(s, `location.origin !== "https://www.guangyapan.com"`) || !strings.Contains(s, `"credentials_aMe-8VSlkrbQXpUR"`) {
		t.Fatal(s)
	}
}

func TestHoldSpeed(t *testing.T) {
	for v, want := range map[float64]float64{0: 2.5, -1: 0, 2: 2, 4: 4, 9: 2.5, 1: 2.5} {
		if got := holdSpeed(v); got != want {
			t.Errorf("%v: %v", v, got)
		}
	}
}

func TestQuickSpeed(t *testing.T) {
	for v, want := range map[float64]float64{0: 3, -1: 3, 1: 3, 1.5: 1.5, 3: 3, 4: 4, 9: 3} {
		if got := quickSpeed(v); got != want {
			t.Errorf("%v: %v", v, got)
		}
	}
}
