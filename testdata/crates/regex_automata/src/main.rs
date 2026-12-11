use regex_automata::dfa::{dense, regex::Regex as DfaRegex, Automaton};
use regex_automata::hybrid::regex::Regex as LazyRegex;
use regex_automata::meta::Regex;
use regex_automata::nfa::thompson::pikevm::PikeVM;
use regex_automata::util::syntax;
use regex_automata::{Anchored, Input, Match, MatchKind, PatternID};

fn main() {
    let re = Regex::new(r"(?<year>\d{4})-(?<month>\d{2})-(?<day>\d{2})").unwrap();
    let hay = "dates: 2024-01-15, 1999-12-31 and 2000-02-29.";
    for m in re.find_iter(hay) {
        println!("{:?} {}", m.range(), &hay[m.range()]);
    }
    let mut caps = re.create_captures();
    re.captures(hay, &mut caps);
    println!("{:?}", caps.get_group_by_name("month").map(|s| &hay[s.range()]));
    println!("{} {}", re.is_match(hay), re.is_match("none"));
    println!("{} {}", re.captures_len(), re.pattern_len());
    for (i, c) in re.captures_iter(hay).enumerate() {
        println!("{} {:?} {:?}", i, c.get_group(1), c.get_match());
    }

    let multi = Regex::new_many(&[r"[a-z]+", r"[0-9]+", r"\s+"]).unwrap();
    let toks: Vec<(usize, &str)> =
        multi.find_iter("abc 123 de").map(|m| (m.pattern().as_usize(), &"abc 123 de"[m.range()])).collect();
    println!("{:?}", toks);

    let input = Input::new("xxabcabc").range(2..).anchored(Anchored::Yes);
    println!("{:?}", Regex::new("(abc)+").unwrap().find(input));
    println!("{:?}", Regex::new("(abc)+").unwrap().find("xxabcabc"));

    let vm = PikeVM::new(r"(\w+)@(\w+)\.com").unwrap();
    let mut cache = vm.create_cache();
    let mut caps = vm.create_captures();
    vm.captures(&mut cache, "mail bob@example.com now", &mut caps);
    println!("{:?} {:?}", caps.get_group(1), caps.get_group(2));

    let dfa = DfaRegex::new(r"[a-z]+ing").unwrap();
    let ms: Vec<Match> = dfa.find_iter("singing and dancing, walk").collect();
    println!("{:?}", ms);
    let lazy = LazyRegex::new(r"(?i)hello\s+world").unwrap();
    let mut cache = lazy.create_cache();
    println!("{:?}", lazy.find(&mut cache, "say HeLLo   WORLD!"));

    let d = dense::DFA::new(r"a+b").unwrap();
    println!("{}", d.is_always_start_anchored());
    let cfg = syntax::Config::new().case_insensitive(true).unicode(false);
    let re2 = Regex::builder().syntax(cfg).build(r"straße").unwrap();
    println!("{:?} {:?}", re2.find("STRAßE"), re2.find("STRASSE"));
    let re3 = Regex::builder()
        .configure(Regex::config().match_kind(MatchKind::All))
        .build_many(&["a", "ab"])
        .unwrap();
    println!("{:?}", re3.find("ab"));
    println!("{:?}", PatternID::new(3).unwrap().as_usize());
}
