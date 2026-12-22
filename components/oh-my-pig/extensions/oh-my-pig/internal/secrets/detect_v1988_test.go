package secrets

import "testing"

const testHighEntropy = "aB9$kL2mN8pQ4rT7vW1xZ3"

// upstream: packages/coding-agent/test/secrets-detect.test.ts: "accepts high entropy only for a standalone token", "protects the entire credential with a filename-like suffix"
func TestDetectStillFlagsGeneratedTokens(t *testing.T) {
	for _, token := range []string{
		"Xk3pQ9aZ_m2Rt7Lw-8vNc4Hy",
		"Xk3-pQ9-aZ2-mRt-7Lw-vNc-4Hy",
		"mRt-vNc-kLw-pQz-aZb-xYc-qWe",
		"ABCD-1234-EFGH-5678-IJKL",
		// Random groups stay suspicious when brackets split them.
		"Xk3(pQ9<aZ2>mRt[7Lw]vNc",
		"@" + testHighEntropy,
		testHighEntropy + ".com",
		"Xk3.pQ9.aZ2.mRt.7Lw.vNc.key",
	} {
		got := DetectSecrets(token)
		if len(got) != 1 || got[0].Kind != KindHighEntropy || got[0].Value != token {
			t.Errorf("%q should be one high-entropy token, got %+v", token, got)
		}
	}
}

// upstream: packages/coding-agent/test/secrets-detect.test.ts: "ignores non-secret input %s"
func TestDetectIgnoresReadableNames(t *testing.T) {
	for _, text := range []string{
		"b171dfad5291605864ea5ab6d0fd85e226b0bc3b",
		"de305d54-75b4-431b-adb2-eb6b9e546014",
		"/usr/local/bin/file.ts",
		"relative8/path3/to/lib17/File33.ts",
		`C:\Users\a1B2c3D4e5F6g7H8\file.txt`,
		`"C:\Users\me\Downloads\Report_2026Q4.pdf"`,
		`notes\mem\feedback\Check2.md`,
		"@Screenshot_2026-12-03_11-49-51.png",
		"https://example.com/foo/bar",
		"RandomA5b6C7d8E9f0@example.com",
		"camelCaseLongIdentifierName",
		"a-long-but-readable-kebab-identifier",
		"a_long_but_readable_snake_identifier",
		"PrayStation_POEM_6_DOME_v2.mp4",
		"PrayStation_POEM_6_DOME_v2",
		"getUserId_fromSessionToken",
		"XMLHttpRequest_polyfill_test",
		"fooBar_bazQux_isOkToRun",
		// A word may end in a number.
		"__builtin_ia32_pmovmskb128",
		"EVP_sha256_digest_init",
		"XMLHttpRequest2_onload",
		// `::` and code punctuation separate name parts.
		"std::collections::HashMap",
		"Perspective(Option<Length>)",
		"HashMap<String,Option<usize>>",
		"Screenshot_2026-12-03_11-49-51.png",
		"report-Q4_FINAL_v3.docx",
		"PrayStation_POEM_6_DOME_1080p.mp4",
		// Digits plus one or two letters of one case is a tag.
		"nvidia-580xx-dkms-580.196.07-2",
		"d41d8cd98f00b204e9800998ecf8427e.JPG",
		"@s:random-a1B2c3D4e5F6g7h8",
		"$$CREDENTIAL_UCJ4FX2TWKQ6490:AA$$",
		"API_KEY=" + testHighEntropy,
		"0123456789abcdef0123456789abcdef",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"Ab1Ab1Ab1Ab1Ab1Ab1Ab1Ab1",
		"为什么我的Docker容器启动之后马上就退出了",
	} {
		if got := DetectSecrets(text); len(got) != 0 {
			t.Errorf("%q should not be flagged, got %+v", text, got)
		}
	}
}

// omp v19.8.8 also drops a token that averages 2.5 or more characters per
// cl100k token. The port has no tokenizer, so a type expression with a short
// mixed-case part is still flagged. This pins the stricter behaviour.
func TestDetectKeepsFlaggingWhatOnlyTheTokenizerGateClears(t *testing.T) {
	if got := DetectSecrets("HashMap<String,Vec<u8>>"); len(got) != 1 || got[0].Kind != KindHighEntropy {
		t.Fatalf("got %+v", got)
	}
}

func TestSlugPartShapes(t *testing.T) {
	for part, want := range map[string]bool{
		"sha256": true, "v2": true, "Q4": true, "1080p": true, "580xx": true, "580XX": true,
		"580xX": false, "58xx": false, "580xxx": false, "Xk3": false, "mRt": false, "aZ2": false, "k3j9": false,
	} {
		if got := reSlugPart.MatchString(part); got != want {
			t.Errorf("reSlugPart(%q) = %v, want %v", part, got, want)
		}
	}
}
