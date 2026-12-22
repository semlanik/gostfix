package wizard

import (
	"strings"
	"testing"
)

func checkErr(t *testing.T, input any, err error, want bool) {
	t.Helper()
	if (err != nil) != want {
		t.Errorf("%q: error = %v, want error %v", input, err, want)
	}
}

func TestValidateDomain(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{"example.com", false}, {"Example.com", true}, {"example.com\n", true},
		{"exämple.com", true}, {"", true},
	}
	for _, tt := range tests {
		checkErr(t, tt.value, ValidateDomain(tt.value), tt.wantErr)
	}
}

func TestValidateMongoHost(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{"db.example.com", false}, {"DB.example.com", false}, {"127.0.0.1", false},
		{"::1", false}, {"a:27017", true}, {"mongodb://x", true}, {"a b", true},
		{"a\n", true}, {"dätabase", true}, {"", true},
		{"localhost", false}, {"mongo-1", false}, {"-a", true}, {"a-", true}, {"a..b", true}, {"a.", true},
	}
	for _, tt := range tests {
		checkErr(t, tt.value, ValidateMongoHost(tt.value), tt.wantErr)
	}
}

func TestValidateFullName(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{"", false}, {"Alice A", false}, {"Alice_2", false},
		{strings.Repeat("a", 127), false}, {strings.Repeat("a", 128), true},
		{"Aliceé", true}, {"Alice\n", true},
	}
	for _, tt := range tests {
		checkErr(t, tt.value, ValidateFullName(tt.value), tt.wantErr)
	}
}

func TestValidatePassword(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{"AliceA1!", false}, {strings.Repeat("a", 72), false},
		{strings.Repeat("a", 73), true}, {strings.Repeat("a", 7), true},
		{strings.Repeat("é", 4), false}, {"password\n", true}, {"", true},
	}
	for _, tt := range tests {
		checkErr(t, tt.value, ValidatePassword(tt.value), tt.wantErr)
	}
}

func TestValidateSecretLine(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{"", false}, {"AliceA1!", false}, {"pässword", false},
		{"password\n", true}, {"password\t", true},
	}
	for _, tt := range tests {
		checkErr(t, tt.value, ValidateSecretLine(tt.value), tt.wantErr)
	}
}

func TestValidateEmail(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{"alice@example.com", false}, {"Alice@example.com", true},
		{"alice@example.com\n", true}, {"alice@example.com/path", true},
		{`alice@example.com"`, true},
		// Valid addresses, but not usable as file names.
		{"a/b@example.com", true}, {`"alice"@example.com`, true}, {`"../x"@example.com`, true},
		{"alicé@example.com", true}, {"", true},
	}
	for _, tt := range tests {
		checkErr(t, tt.value, ValidateEmail(tt.value), tt.wantErr)
	}
}

func TestValidateEmailIn(t *testing.T) {
	tests := []struct {
		email, domain string
		wantErr       bool
	}{
		{"alice@example.com", "example.com", false},
		{"alice@other.com", "example.com", true},
		{"Alice@example.com", "example.com", true},
		{"alice@example.com\n", "example.com", true},
	}
	for _, tt := range tests {
		checkErr(t, tt.email, ValidateEmailIn(tt.email, tt.domain), tt.wantErr)
	}
}
