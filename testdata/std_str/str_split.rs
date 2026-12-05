fn show<'a, I: Iterator<Item = &'a str>>(label: &str, it: I) {
    println!("{}: {:?}", label, it.collect::<Vec<_>>());
}

fn main() {
    show("split char", "a,b,,c,".split(','));
    show("split str", "one--two----three".split("--"));
    show("split closure", "a1b22c333d".split(|c: char| c.is_ascii_digit()));
    show("split set", "a-b_c d".split(&['-', '_', ' '][..]));
    show("split ws char", "a b  c".split(' '));
    show("split empty input", "".split(','));
    show("split empty pat", "abc".split(""));
    show("split rev", "a,b,c".split(',').rev());
    show("rsplit", "a,b,c".rsplit(','));
    show("rsplit str", "aXXbXXc".rsplit("XX"));
    show("rsplit overlap", "aaa".rsplit("aa"));
    show("split overlap", "aaa".split("aa"));
    show("splitn 2", "a,b,c,d".splitn(2, ','));
    show("splitn 1", "a,b,c,d".splitn(1, ','));
    show("splitn 0", "a,b,c,d".splitn(0, ','));
    show("splitn 10", "a,b,c,d".splitn(10, ','));
    show("rsplitn 2", "a,b,c,d".rsplitn(2, ','));
    show("rsplitn 3", "a,b,c,d".rsplitn(3, ","));
    show("split_terminator", "a;b;c;".split_terminator(';'));
    show("split_terminator2", "a;b;c;;".split_terminator(';'));
    show("split_terminator empty", "".split_terminator(';'));
    show("rsplit_terminator", "a;b;c;".rsplit_terminator(';'));
    show("split_inclusive", "a\nb\nc".split_inclusive('\n'));
    show("split_inclusive2", "a\nb\n".split_inclusive('\n'));
    show("split_inclusive3", "".split_inclusive('\n'));
    show("split_whitespace", "  hello \t world\n\u{a0}foo\u{3000}bar  ".split_whitespace());
    show("split_whitespace empty", "   ".split_whitespace());
    show("split_ascii_whitespace", " a\u{a0}b  c ".split_ascii_whitespace());
    show("lines", "one\ntwo\r\nthree\n\nfive\n".lines());
    show("lines no trailing", "a\nb".lines());
    show("lines cr", "a\r\nb\r".lines());
    show("lines empty", "".lines());
    show("lines blank", "\n\n".lines());
    show("lines rev", "a\nb\nc".lines().rev());
    show("matches", "abcXXabcYYabc".matches("abc"));
    show("matches digits", "a1b22c333".matches(|c: char| c.is_ascii_digit()));
    show("rmatches", "abcabc".rmatches("bc"));
    println!("{:?}", "abcXabc".match_indices("abc").collect::<Vec<_>>());
    println!("{:?}", "aaaa".match_indices("aa").collect::<Vec<_>>());
    println!("{:?}", "aaaa".rmatch_indices("aa").collect::<Vec<_>>());
    println!("{:?}", "a b c".match_indices(' ').collect::<Vec<_>>());
    println!("{:?}", "key=value=more".split_once('='));
    println!("{:?}", "key=value=more".rsplit_once('='));
    println!("{:?}", "novalue".split_once('='));
    println!("{:?}", "a::b::c".split_once("::"));
    println!("{:?}", "a::b::c".rsplit_once("::"));
    println!("{:?}", "=".split_once('='));
    println!("{:?}", "hello".split_at(2));
    println!("{:?}", "héllo".split_at(3));
    println!("{:?}", "héllo".split_at_checked(2));
    println!("{:?}", "héllo".split_at_checked(6));

    let csv = "name,age\nalice,30\nbob,25\n";
    let rows: Vec<Vec<&str>> = csv.lines().map(|l| l.split(',').collect()).collect();
    println!("{:?}", rows);
    let total: u32 = rows[1..].iter().map(|r| r[1].parse::<u32>().unwrap()).sum();
    println!("{}", total);
    let words = "the cat sat on the mat";
    let longest = words.split(' ').max_by_key(|w| w.len()).unwrap();
    println!("{}", longest);
    let caps: Vec<String> = words
        .split_whitespace()
        .map(|w| {
            let mut cs = w.chars();
            match cs.next() {
                Some(f) => f.to_uppercase().collect::<String>() + cs.as_str(),
                None => String::new(),
            }
        })
        .collect();
    println!("{}", caps.join(" "));
    println!("{}", "a,b,c".split(',').count());
    println!("{:?}", "a,b,c".split(',').last());
    println!("{:?}", "a,b,c".split(',').nth(1));
    let mut it = "x=1;y=2".split(';');
    println!("{:?} {:?} {:?}", it.next(), it.next(), it.next());
}
