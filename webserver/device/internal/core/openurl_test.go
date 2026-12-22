package core

import "testing"

func TestAndroidOpenURLFailure(t *testing.T) {
	// The success line echoes the URL, so error words inside it are not a
	// failure signal.
	success := "Starting: Intent { act=android.intent.action.VIEW dat=https://example.com/search?q=Error:foo&msg=Error%20type%203 }\n"
	if failure := AndroidOpenURLFailure(success); failure != "" {
		t.Fatalf("success output with Error: in URL reported failure %q", failure)
	}

	// Real failures on their own lines are still detected.
	failed := "Starting: Intent { act=android.intent.action.VIEW dat=https://example.com/search?q=Error:foo }\n" +
		"Error type 3\n" +
		"Error: Activity not started, unable to resolve Intent"
	failure := AndroidOpenURLFailure(failed)
	if failure == "" || failure != "Error type 3\nError: Activity not started, unable to resolve Intent" {
		t.Fatalf("failure = %q", failure)
	}

	exception := "Starting: Intent { act=android.intent.action.VIEW dat=https://example.com }\n" +
		"Exception occurred while executing 'start':\n" +
		"java.lang.SecurityException: Permission Denial"
	if failure := AndroidOpenURLFailure(exception); failure == "" {
		t.Fatal("expected exception output to report failure")
	}
}

func TestValidateOpenURL(t *testing.T) {
	for _, raw := range []string{
		"http://example.com",
		"https://example.com",
		"https://example.com/path?a=1&b=2#frag",
		"HTTP://EXAMPLE.COM",
		"  https://example.com/path  ",
		"http://192.0.2.10:8080/path",
	} {
		if err := ValidateOpenURL(raw); err != nil {
			t.Errorf("ValidateOpenURL(%q) = %v, want nil", raw, err)
		}
	}

	for _, raw := range []string{
		"",
		"   ",
		"example.com",
		"//example.com",
		"ftp://example.com/file",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"mailto:user@example.com",
		"https:///missing-host",
		"http://:8080/path",
		"https://exa mple.com",
		"http://[::1",
	} {
		if err := ValidateOpenURL(raw); err == nil {
			t.Errorf("ValidateOpenURL(%q) = nil, want error", raw)
		}
	}
}
