use aho_corasick::{AhoCorasick, AhoCorasickKind, MatchKind};

fn main() {
    let patterns = ["apple", "maple", "Snapple", "app"];
    let hay = "Nobody likes maple in their apple flavored Snapple.";
    let ac = AhoCorasick::new(patterns).unwrap();
    for m in ac.find_iter(hay) {
        println!("{} {}..{} {}", m.pattern().as_usize(), m.start(), m.end(), &hay[m.range()]);
    }
    println!("overlapping:");
    for m in ac.find_overlapping_iter("appleapp") {
        println!("{} {}..{}", m.pattern().as_usize(), m.start(), m.end());
    }
    println!("patterns_len={} is_match={} {}", ac.patterns_len(), ac.is_match(hay), ac.is_match("xyz"));
    println!("{}", ac.replace_all(hay, &["A", "M", "S", "a"]));

    let leftmost = AhoCorasick::builder()
        .match_kind(MatchKind::LeftmostFirst)
        .ascii_case_insensitive(true)
        .build(["Sam", "Samwise"])
        .unwrap();
    let m = leftmost.find("SAMWISE").unwrap();
    println!("{} {}..{}", m.pattern().as_usize(), m.start(), m.end());
    let longest = AhoCorasick::builder()
        .match_kind(MatchKind::LeftmostLongest)
        .build(["Sam", "Samwise"])
        .unwrap();
    let m = longest.find("Samwise").unwrap();
    println!("{} {}..{}", m.pattern().as_usize(), m.start(), m.end());

    let dfa = AhoCorasick::builder().kind(Some(AhoCorasickKind::DFA)).build(["foo", "bar"]).unwrap();
    println!("{:?}", dfa.find_iter("foobarfoo").map(|m| m.start()).collect::<Vec<_>>());
    let mut out = Vec::new();
    ac.try_stream_replace_all("an apple, a maple".as_bytes(), &mut out, &["1", "2", "3", "4"]).unwrap();
    println!("{}", String::from_utf8(out).unwrap());
}
