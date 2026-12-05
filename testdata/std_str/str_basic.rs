fn main() {
    let s = "Hello, Wörld! 你好";
    println!("{} {} {}", s.len(), s.chars().count(), s.is_empty());
    println!("{}", "".is_empty());
    for (i, c) in s.char_indices().filter(|(_, c)| !c.is_ascii()) {
        println!("{} {} {}", i, c, c.len_utf8());
    }
    let bytes: Vec<u8> = "añb".bytes().collect();
    println!("{:?}", bytes);
    println!("{:?}", "añb".as_bytes());
    println!("{:?}", "abc".bytes().rev().collect::<Vec<_>>());
    println!("{:?}", "abc".chars().rev().collect::<String>());
    println!("{:?}", "añb".char_indices().rev().collect::<Vec<_>>());

    // trimming
    let t = " \t\n  padded text \u{a0}\u{3000}\r\n";
    println!("[{}]", t.trim());
    println!("[{}]", t.trim_start().trim_end());
    println!("{:?} {:?}", t.trim_start(), t.trim_end());
    println!("{:?}", "xxabcxx".trim_matches('x'));
    println!("{:?}", "xxabcxx".trim_start_matches('x'));
    println!("{:?}", "xxabcxx".trim_end_matches('x'));
    println!("{:?}", "abcabcXabcabc".trim_start_matches("abc"));
    println!("{:?}", "abcabcXabcabc".trim_end_matches("abc"));
    println!("{:?}", "123abc456".trim_matches(|c: char| c.is_ascii_digit()));
    println!("{:?}", "123abc456".trim_matches(char::is_numeric));
    println!("{:?}", "-+-abc-+-".trim_matches(&['-', '+'][..]));
    println!("{:?}", "-+-abc-+-".trim_matches(['-', '+']));
    println!("{:?} {:?}", "prefix_rest".strip_prefix("prefix_"), "prefix_rest".strip_prefix("nope"));
    println!("{:?} {:?}", "file.rs".strip_suffix(".rs"), "file.rs".strip_suffix('x'));
    println!("{:?}", "".strip_prefix(""));

    // searching
    let h = "the quick brown fox jumps over the lazy dog";
    println!("{} {} {}", h.starts_with("the"), h.starts_with('t'), h.starts_with(|c: char| c.is_uppercase()));
    println!("{} {} {}", h.ends_with("dog"), h.ends_with('g'), h.ends_with("cat"));
    println!("{} {} {}", h.contains("quick"), h.contains('z'), h.contains(char::is_whitespace));
    println!("{} {}", h.contains(&['x', 'y'][..]), h.contains(&String::from("lazy")));
    println!("{:?} {:?} {:?}", h.find("the"), h.rfind("the"), h.find("cat"));
    println!("{:?} {:?}", h.find('o'), h.rfind('o'));
    println!("{:?}", h.find(|c: char| c == 'q' || c == 'b'));
    println!("{:?}", h.rfind(char::is_whitespace));
    println!("{:?}", "añb€c".find('€'));
    println!("{:?}", "".find(""));
    println!("{:?}", "abc".find(""));
    println!("{:?}", "abc".rfind(""));

    // case
    println!("{} {}", "Hello".to_uppercase(), "Hello".to_lowercase());
    println!("{} {}", "Hello".to_ascii_uppercase(), "HELLO ÄÖ".to_ascii_lowercase());
    println!("{}", "straße".to_uppercase());
    println!("{}", "ÀÉÎÕÜ".to_lowercase());
    println!("{} {}", "Hello".eq_ignore_ascii_case("hELLO"), "Hello".eq_ignore_ascii_case("Hell"));
    println!("{}", "ab".repeat(3));
    println!("[{}]", "ab".repeat(0));
    println!("{} {}", "abc".is_ascii(), "abç".is_ascii());

    // misc
    let owned: String = "slice".to_owned();
    let owned2 = "slice".to_string();
    println!("{}", owned == owned2);
    println!("{}", owned.as_str() == "slice");
    println!("{:?}", "a-b_c d".replace(|c: char| !c.is_alphanumeric(), "+"));
    println!("{:?}", "aaa".replace("a", "bb"));
    println!("{:?}", "aaa".replacen("a", "b", 2));
    println!("{:?}", "abc".replace("", "-"));
    println!("{:?}", "ab".replace('a', ""));
    println!("{:?}", "Mary had a little lamb".replace("l", "L"));
    println!("{:?}", "x".replacen('x', "y", 0));
}
