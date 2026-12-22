#!/usr/bin/env node
/**
 * Deterministic generator and oracle for the perl in-place interceptor rule.
 *
 * Reads the rule's pattern from `interceptor_defaults_v19.8.8.json` (omp
 * v19.8.8's `bashInterceptor.patterns` default), builds 50,000 command lines
 * from a fixed Mulberry32 seed, evaluates each with the JavaScript RegExp, and
 * writes `interceptor_perl_diff.txt.gz`: one `<0|1>\t<JSON command>` per line.
 *
 * Usage: node internal/shell/testdata/gen_interceptor_perl_diff.mjs
 */
import * as fs from "node:fs";
import * as path from "node:path";
import * as zlib from "node:zlib";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const rules = JSON.parse(fs.readFileSync(path.join(here, "interceptor_defaults_v19.8.8.json"), "utf8"));
const rule = rules.find(r => r.message.includes("perl -i"));
const re = new RegExp(rule.pattern);

function mulberry32(seed) {
	let a = seed >>> 0;
	return () => {
		a |= 0;
		a = (a + 0x6d2b79f5) | 0;
		let t = Math.imul(a ^ (a >>> 15), 1 | a);
		t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
		return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
	};
}
const rng = mulberry32(0x19_08_08);
const pick = items => items[Math.floor(rng() * items.length)];

const LEAD = ["", "", "", "", "", " ", "\t", "  ", "\n", "\u00a0"];
const SEP = [" ", " ", " ", " ", " ", " ", "  ", "\t", " \t", "\n", ""];
const CLUSTER = ["p", "n", "i", "l", "a", "w", "0", "7", "s", "S", "T", "U", "X", "d", "V", "dt", "c", "f", "g", "u", "W", "t"];
const VALUE_SW = ["e", "E", "I", "m", "M", "C", "D", "F", "x", "d:", "d=", "dt:", "dt=", "V:", "V"];
const ARGS = [
	"1", "'s/a/b/'", "\"s/a/b/\"", "'print 1'", "\"a\\\"b\"", "foo.bak", ".bak", "a\\ b", "\\", "'", "\"", "\"a\\", "#x",
	"é", "😀x", "a;b", "a|b", "a&b", "(x)", "<in", ">out", "Module=arg", "-i", "i", "s/x/y/", "'a b' c", "\"x\ny\"", "a\\\nb", "",
];
const TAIL = ["", " file.txt", " f1 f2", " -- file", " ; rm x", " | cat", "\n"];
const FIXED = [
	"perl -pi -e 's/a/b/' file.txt", "perl -i -pe 's/a/b/' file.txt", "perl -pe 1 -i file.txt", "perl -e 'print 1'",
	"perl -i.bak -pe 1 f", "perl -pi.bak -e 1 f", "perl script.pl -i", "perl -- -i", "perl - -i", "perl -d:Trace -i f",
	"perl -dt:T -i f", "perl -V:version -i", "perl -Vi", "perl -di", "perl -e '-i'", "perl -e 1 -ni f", "perl -I lib -pi -e 1 f",
	"perl -I#x -i f", "perl -e #x -i f", "perl -Mstrict -i -pe 1 f", "perl -x -i f", "perl -xdir -i f", "perl -C7 -i f",
	"perl -F: -i f", "perl -F -i f", "perl -pe '1' --in-place", "perl\t-pi -e 1 f", " perl -pi -e 1 f", "perl -pi", "perl -i",
	"perl -e \"a\\\" -i\" f", "perl -e 'a' 'b' -i", "perl -e a\\ -i f", "/usr/bin/perl -pi -e 1 f", "perl5 -pi -e 1 f", "perl",
	"perl ", "perl -", "perl -e", "perl -e ", "perl -pe 1 -- -i", "perl -ep -i f", "perl -ne 'print' -i.orig f",
];

function switchWord() {
	const kind = rng();
	let word = "-";
	const n = Math.floor(rng() * 3);
	for (let i = 0; i < n; i++) word += pick(CLUSTER);
	if (kind < 0.45) {
		word += pick(VALUE_SW);
		const form = rng();
		if (form < 0.4) word += pick(ARGS);
		else if (form < 0.8) word += pick(SEP) + pick(ARGS);
		if (rng() < 0.15) word += pick(ARGS);
	} else if (kind < 0.6) {
		word += pick(ARGS);
	}
	return word;
}

function generate(index) {
	if (index < FIXED.length) return FIXED[index];
	let line = pick(LEAD) + pick(["perl", "perl", "perl", "perl", "perl", "perl", "perl", "perl", "Perl", "perlx", "perl5.36", "xperl"]) + pick(SEP);
	const count = Math.floor(rng() * 5);
	for (let i = 0; i < count; i++) line += switchWord() + pick(SEP);
	if (rng() < 0.3) line += pick(ARGS) + pick(SEP);
	const last = rng();
	if (last < 0.4) {
		line += "-";
		const n = Math.floor(rng() * 3);
		for (let i = 0; i < n; i++) line += pick(CLUSTER);
		line += pick(["i", "i", "i", "i.bak", "I", "e"]);
	} else if (last < 0.6) line += switchWord();
	return line + pick(TAIL);
}

const lines = [];
let matched = 0;
for (let i = 0; i < 50_000; i++) {
	const command = generate(i);
	const hit = re.test(command);
	if (hit) matched++;
	lines.push(`${hit ? 1 : 0}\t${JSON.stringify(command)}`);
}
fs.writeFileSync(path.join(here, "interceptor_perl_diff.txt.gz"), zlib.gzipSync(`${lines.join("\n")}\n`, { level: 9 }));
console.log(`wrote ${lines.length} lines, ${matched} matched`);
