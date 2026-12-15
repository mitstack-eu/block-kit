package contract_test

// contract.ParseReachTemplate reads one spec.reaches entry as an exact host, refusing every form that names more than one host.

import (
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
)

func literal(s string) contract.ReachLabel     { return contract.ReachLabel{Literal: s} }
func placeholder(s string) contract.ReachLabel { return contract.ReachLabel{Placeholder: s} }

func TestParseReachTemplate_ReadsEachLabelPlaceholderAndPort(t *testing.T) {
	cases := []struct {
		entry string
		want  contract.ReachTemplate
	}{
		{"api.example.com", contract.ReachTemplate{
			Labels: []contract.ReachLabel{literal("api"), literal("example"), literal("com")}, Port: 443}},
		{"{queue}.{tier}.queues.{region}.example.com", contract.ReachTemplate{
			Labels: []contract.ReachLabel{placeholder("queue"), placeholder("tier"), literal("queues"), placeholder("region"),
				literal("example"), literal("com")}, Port: 443}},
		{"{bucketName}.s3.example.com:8443", contract.ReachTemplate{
			Labels: []contract.ReachLabel{placeholder("bucketName"), literal("s3"), literal("example"), literal("com")},
			Port:   8443}},
		{"{zone:name}", contract.ReachTemplate{WholeName: "zone", Port: 443}},
		{"{app_host:name}:8443", contract.ReachTemplate{WholeName: "app_host", Port: 8443}},
		{"xn--bcher-kva.example.com", contract.ReachTemplate{
			Labels: []contract.ReachLabel{literal("xn--bcher-kva"), literal("example"), literal("com")}, Port: 443}},
		{"{x}.example.com", contract.ReachTemplate{
			Labels: []contract.ReachLabel{placeholder("x"), literal("example"), literal("com")}, Port: 443}},
		{"{x}.example.co.uk", contract.ReachTemplate{
			Labels: []contract.ReachLabel{placeholder("x"), literal("example"), literal("co"), literal("uk")}, Port: 443}},
		{"{bucket}.s3.amazonaws.com", contract.ReachTemplate{
			Labels: []contract.ReachLabel{placeholder("bucket"), literal("s3"), literal("amazonaws"), literal("com")}, Port: 443}},
	}
	for _, tc := range cases {
		t.Run(tc.entry, func(t *testing.T) {
			got, err := contract.ParseReachTemplate(tc.entry)

			if err != nil {
				t.Fatalf("ParseReachTemplate(%q) = %v, want it read", tc.entry, err)
			}
			wantField(t, "ParseReachTemplate("+tc.entry+")", got, tc.want)
		})
	}
}

func TestParseReachTemplate_RefusesAnEntryThatNamesNoExactHost(t *testing.T) {
	cases := []struct {
		label, entry string
		wants        []string
	}{
		{"an empty entry", "", []string{"empty"}},
		{"a port with no host", ":443", []string{"empty host"}},
		{"a wildcard label", "*.example.com", []string{`"*.example.com"`, "wildcard"}},
		{"a wildcard inside a label", "api*.example.com", []string{"wildcard"}},
		{"a suffix, with an empty first label", ".example.com", []string{"empty label"}},
		{"a name ending in a dot", "api.example.com.", []string{"empty label"}},
		{"a pattern", "api-[0-9].example.com", []string{`"api-[0-9]"`, "not a DNS label"}},
		{"an IPv4 address", "10.0.0.1", []string{"IP address"}},
		{"an IPv4 address and port", "10.0.0.1:443", []string{"IP address"}},
		{"an IPv4 range", "10.0.0.0/8", []string{"IP range"}},
		{"an IPv6 address", "2001:db8::1", []string{"IP address"}},
		{"a bracketed IPv6 address and port", "[2001:db8::1]:443", []string{"IP address"}},
		{"an IPv6 range", "2001:db8::/32", []string{"IP range"}},
		{"a scheme", "https://api.example.com", []string{"scheme"}},
		{"a path", "api.example.com/v1", []string{"path"}},
		{"a name of one label", "localhost", []string{"two or more labels"}},
		{"a capital letter", "API.example.com", []string{"lowercase"}},
		{"a label of 64 characters", strings.Repeat("a", 64) + ".example.com", []string{"63"}},
		{"a name longer than 253 characters", strings.Repeat("abcdefghi.", 25) + "example.com", []string{"253"}},
		{"port 22", "api.example.com:22", []string{"port 22"}},
		{"port 0", "api.example.com:0", []string{"port", "1 to 65535"}},
		{"a port past 65535", "api.example.com:65536", []string{"port", "1 to 65535"}},
		{"a port that is a name", "api.example.com:https", []string{"port"}},
		{"a port with a plus sign", "api.example.com:+443", []string{`"+443"`, "plain digits"}},
		{"a port with a leading zero", "api.example.com:0443", []string{`"0443"`, "plain digits"}},
		{"IPv4 shorthand of two numbers", "127.1", []string{`"1"`, "start with a letter"}},
		{"IPv4 shorthand of one number", "1.1", []string{`"1"`, "start with a letter"}},
		{"IPv4 shorthand in hexadecimal", "0x7f.1", []string{`"1"`, "start with a letter"}},
		{"IPv4 in octal", "0177.0.0.1", []string{`"1"`, "start with a letter"}},
		{"a brace closing no placeholder", "a}.example.com", []string{"never opened"}},
		{"a placeholder closed twice", "{a}}.example.com", []string{"never opened"}},
		{"a placeholder inside a label", "api-{region}.example.com", []string{"whole label"}},
		{"a placeholder in the second-level label", "api.{region}.com", []string{`"api.{region}.com"`, `"com"`, "public suffix"}},
		{"a placeholder in the top-level label", "api.example.{tld}", []string{`"api.example.{tld}"`, "ends in a placeholder"}},
		{"placeholders alone", "{a}.{b}", []string{"ends in a placeholder"}},
		{"a placeholder before a top-level label alone", "{x}.com", []string{`"{x}.com"`, `"com"`, "public suffix", `"example.com"`}},
		{"a placeholder before a public suffix of two labels", "{x}.co.uk", []string{`"{x}.co.uk"`, `"co.uk"`, "public suffix", `"example.co.uk"`}},
		{"a placeholder before a top-level label no suffix rule lists", "{x}.internal", []string{`"internal"`, "public suffix"}},
		{"a whole-name placeholder beside a label", "api.{zone:name}", []string{"whole-name placeholder", "alone"}},
		{"a placeholder marker the kit does not know", "{zone:url}", []string{`"url"`, "name"}},
		{"an empty placeholder", "{}.example.com", []string{"placeholder name"}},
		{"a placeholder name holding a space", "{reg ion}.example.com", []string{"placeholder name"}},
		{"a placeholder name holding a dot", "{a.b}.example.com", []string{"placeholder name"}},
		{"a placeholder left open", "{region.example.com", []string{"placeholder"}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			_, err := contract.ParseReachTemplate(tc.entry)

			requireErrorNaming(t, "ParseReachTemplate("+tc.entry+")", err, tc.wants...)
		})
	}
}

func TestIsReachLabel_AdmitsOneLowercaseDNSLabelAlone(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"fr-par", true},
		{"a1b2c3", true},
		{strings.Repeat("a", 63), true},
		{"", false},
		{"fr.par", false},
		{"*", false},
		{"10.0.0.1", false},
		{"-par", false},
		{"par-", false},
		{"Par", false},
		{"fr_par", false},
		{strings.Repeat("a", 64), false},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			got := contract.IsReachLabel(tc.value)

			if got != tc.want {
				t.Errorf("IsReachLabel(%q) = %v; want %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestIsReachHost_AdmitsAnExactNameOnAPortOtherThan22(t *testing.T) {
	cases := []struct {
		host string
		port int
		want bool
	}{
		{"api.example.com", 443, true},
		{"a.b", 8443, true},
		{"localhost", 443, false},
		{"*.example.com", 443, false},
		{"10.0.0.1", 443, false},
		{"api.example.com", 22, false},
		{"api.example.com", 0, false},
		{"api.example.com", 65536, false},
		{"API.example.com", 443, false},
		{"api.example.com.", 443, false},
		{"api.example.123", 443, false},
		{"example.1a", 443, false},
		{strings.Repeat("abcdefghi.", 24) + "example.com", 443, true},
		{strings.Repeat("abcdefghi.", 25) + "example.com", 443, false},
		{"*", 443, false},
		{".example.com", 443, false},
		{"*example.com", 443, false},
		{"api.*.com", 443, false},
		{"api.example.*", 443, false},
		{"api.example.com.*", 443, false},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			got := contract.IsReachHost(tc.host, tc.port)

			if got != tc.want {
				t.Errorf("IsReachHost(%q, %d) = %v; want %v", tc.host, tc.port, got, tc.want)
			}
		})
	}
}

func TestReachTemplate_AdmitsOnlyTheHostsItsLabelsAndPortName(t *testing.T) {
	cases := []struct {
		entry string
		host  string
		port  int
		want  bool
	}{
		{"api.example.com", "api.example.com", 443, true},
		{"api.example.com", "api.example.com", 8443, false},
		{"api.example.com", "www.example.com", 443, false},
		{"api.example.com", "api.example.com.example.net", 443, false},
		{"api.example.com:8443", "api.example.com", 8443, true},
		{"{bucket}.s3.example.com", "photos.s3.example.com", 443, true},
		{"{bucket}.s3.example.com", "a.photos.s3.example.com", 443, false},
		{"{bucket}.s3.example.com", "s3.example.com", 443, false},
		{"{bucket}.s3.example.com", "photos.s3.example.net", 443, false},
		{"{shop:name}", "shop.example.org", 443, true},
		{"{shop:name}", "localhost", 443, false},
		{"{shop:name}", "shop.example.org", 22, false},
	}
	for _, tc := range cases {
		t.Run(tc.entry+" "+tc.host, func(t *testing.T) {
			template, err := contract.ParseReachTemplate(tc.entry)
			if err != nil {
				t.Fatalf("ParseReachTemplate(%q) = %v; want a template", tc.entry, err)
			}

			got := template.Admits(tc.host, tc.port)

			if got != tc.want {
				t.Errorf("ParseReachTemplate(%q).Admits(%q, %d) = %v; want %v", tc.entry, tc.host, tc.port, got, tc.want)
			}
		})
	}
}

func TestOnSharedProviderDomain_HoldsUnderASuffixOfThePublicSuffixListsPrivateSectionAlone(t *testing.T) {
	cases := []struct {
		name   string
		host   string
		shared bool
	}{
		{"a bucket host on a storage domain", "bucket.s3.amazonaws.com", true},
		{"a pages host", "team.github.io", true},
		{"a regional storage host", "bucket.s3.eu-west-1.amazonaws.com", true},
		{"a name a private wildcard rule makes a suffix itself", "node.compute.amazonaws.com", true},
		{"the shared suffix itself", "s3.amazonaws.com", true},
		{"a pages suffix itself", "github.io", true},
		{"a shared host written with a trailing dot", "bucket.s3.amazonaws.com.", true},
		{"a shared host written in mixed case", "Bucket.S3.AmazonAWS.com", true},
		{"a shared host in punycode", "x.xn--gnstigbestellen-zvb.de", true},
		{"the same shared host in Unicode, which is no ASCII DNS name", "x.günstigbestellen.de", true},
		{"a name in Unicode on an ordinary domain, judged by its spelling alone", "bücher.example.com", true},
		{"a name holding a capital I with a dot, which lowercasing would fold to ASCII", "x.exampİ.com", true},
		{"a name holding the Kelvin sign, which lowercasing would fold to ASCII", "x.Kexample.com", true},
		{"a name holding a character no DNS label holds", "bad_name.example.com", true},
		{"a name ending in two dots, which holds an empty label", "x.github.io..", true},
		{"a name under an ICANN suffix of two labels", "shop.example.co.uk", false},
		{"a name under an ordinary registered domain", "api.example.com", false},
		{"an ordinary name written in mixed case", "API.Example.com", false},
		{"an ordinary name written with a trailing dot", "api.example.com.", false},
		{"a name under the registered domain beside a pages suffix", "api.github.com", false},
		{"a name under a top-level domain the list lacks", "node1.cluster.internal", false},
		{"an IPv4 literal", "192.0.2.10", false},
		{"an IPv6 literal", "2001:db8::1", false},
		{"an empty string", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := contract.OnSharedProviderDomain(tc.host)

			if got != tc.shared {
				t.Errorf("OnSharedProviderDomain(%q) = %v; want %v", tc.host, got, tc.shared)
			}
		})
	}
}
