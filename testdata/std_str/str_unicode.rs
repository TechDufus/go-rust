fn main() {
    let s = "añ€😀z";
    for i in 0..=s.len() {
        print!("{}:{} ", i, s.is_char_boundary(i));
    }
    println!();
    println!("{}", s.is_char_boundary(100));
    println!("{:?}", s.get(0..1));
    println!("{:?}", s.get(1..2));
    println!("{:?}", s.get(1..3));
    println!("{:?}", s.get(3..));
    println!("{:?}", s.get(..3));
    println!("{:?}", s.get(..=2));
    println!("{:?}", s.get(5..100));
    println!("{:?}", s.get(4..2));
    println!("{:?}", s.get(..));
    println!("{}", &s[1..3]);
    println!("{}", &s[..1]);
    println!("{}", &s[10..]);
    println!("{}", &s[..=0]);
    println!("{}", &s[0..0].is_empty());
    println!("{:?}", s.chars().map(|c| c.len_utf8()).collect::<Vec<_>>());
    println!("{:?}", s.char_indices().map(|(i, _)| i).collect::<Vec<_>>());
    println!("{:?}", s.chars().rev().collect::<String>());
    println!("{:?}", s.encode_utf16().collect::<Vec<u16>>());
    println!("{:?}", s.bytes().len());

    println!("{}", "ǅungla ǆ".to_uppercase());
    println!("{}", "ΑΣ ΑΣΑ Σ ΑΣ.".to_lowercase());
    println!("{}", "ΣΑΣ".to_lowercase());
    println!("{}", "İstanbul".to_lowercase().len());
    println!("{}", "ﬃ ŉ ǰ".to_uppercase());
    println!("{}", "ÄÖÜ äöü".to_uppercase());
    println!("{}", "ÄÖÜ äöü".to_ascii_uppercase());

    println!("{}", "tab\there".escape_debug());
    println!("{}", "quote\"s and 'single' \\ \n".escape_debug());
    println!("{}", "é€😀\u{7f}".escape_default());
    println!("{}", "é\u{1}".escape_unicode());
    println!("{:?}", "é€😀\u{7f}\u{200b} \u{a0}");
    println!("{:?}", "a\u{301}");
    println!("{:?}", "\u{301}a");
    println!("{:?}", "nul\0end");

    // padding counts chars, not bytes
    println!("[{:>6}] [{:<6}] [{:^6}]", "añ€", "añ€", "añ€");
    println!("[{:.2}] [{:5.1}]", "añ€", "€€€");
    println!("{}", "añ€".len());
    println!("{}", format!("{:-^9}", "é"));

    let w = "héllo wörld";
    println!("{:?}", w.find('ö'));
    println!("{:?}", w.rfind('l'));
    println!("{:?}", w.split('ö').collect::<Vec<_>>());
    println!("{:?}", w.char_indices().filter(|(_, c)| !c.is_ascii()).collect::<Vec<_>>());
    println!("{:?}", w.replace('é', "e").replace('ö', "o"));
    println!("{:?}", w.split_at(w.find(' ').unwrap()));
    println!("{}", w.chars().rev().collect::<String>());
    println!("{:?}", w.bytes().filter(|b| *b >= 128).count());
    println!("{:?}", w.chars().position(|c| c == 'w'));
    println!("{:?}", w.to_uppercase());
    println!("{}", w.chars().nth(1).unwrap());
    println!("{}", w.chars().last().unwrap());

    let cmp = ["é", "e", "f", "z", "Z", "", "éa", "日本"];
    let mut sorted = cmp.to_vec();
    sorted.sort();
    println!("{:?}", sorted);
    println!("{}", "é" > "z");
    println!("{:?}", "abc".cmp("abd"));
    println!("{:?}", "b".partial_cmp("a"));
    println!("{}", "日本語" == "日本語");
}
