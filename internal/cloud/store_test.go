package cloud

import "testing"

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	want := &Session{
		DeviceID:     "device-1",
		Token:        "ap_secret_token",
		APIURL:       "https://api.example.com",
		GRPCEndpoint: "api.example.com:443",
	}
	if err := s.Save(want); err != nil {
		t.Fatalf("save: %v", err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got == nil {
		t.Fatal("load: nil session")
	}
	if got.DeviceID != want.DeviceID || got.Token != want.Token ||
		got.APIURL != want.APIURL || got.GRPCEndpoint != want.GRPCEndpoint {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}

	if err := s.Delete(); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got, err = s.Load()
	if err != nil {
		t.Fatalf("load after delete: %v", err)
	}
	if got != nil {
		t.Fatalf("load after delete: expected nil, got %+v", got)
	}
}

func TestStoreRejectsEmptyToken(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.Save(&Session{DeviceID: "x"}); err == nil {
		t.Fatal("expected error for empty token")
	}
}
