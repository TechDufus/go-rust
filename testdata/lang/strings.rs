fn main() {
    let mut s = String::new();
    s.push_str("Hello");
    s.push(',');
    s += " world";
    println!("{} ({} bytes)", s, s.len());
    println!("{}", s.to_uppercase());
    println!("{}", s.replace("l", "L"));
    let words: Vec<&str> = "the quick  brown fox".split_whitespace().collect();
    println!("{:?}", words);
    let parts: Vec<&str> = "a,b,,c".split(',').collect();
    println!("{:?}", parts);
    println!("{}", words.join("-"));
    let t = "  padded  ";
    println!("[{}] [{}] [{}]", t.trim(), t.trim_start(), t.trim_end());
    println!("{}", "abc".repeat(3));
    let rev: String = "stressed".chars().rev().collect();
    println!("{}", rev);
    println!("{}", "hello".contains("ell"));
    println!("{}", "hello".starts_with("he") && "hello".ends_with("lo"));
    println!("{:?}", "hello".find('l'));
    println!("{:?}", "hello".find("xyz"));
    let name = "Ferris";
    let greeting = format!("Hi, {name}! You are {age} years old.", age = 7);
    println!("{}", greeting);
    for (i, c) in "héllo".char_indices() {
        print!("{}:{} ", i, c);
    }
    println!();
    println!("{}", "héllo".chars().count());
    println!("{}", &s[0..5]);
    let num: i32 = "  123 ".trim().parse().unwrap();
    println!("{}", num + 1);
    let f: f64 = "2.5".parse().unwrap();
    println!("{}", f * 2.0);
    println!("{:?}", "a=1;b=2".split(';').map(|kv| kv.split_once('=').unwrap()).collect::<Vec<_>>());
    let lines = "line one\nline two\nline three";
    for l in lines.lines() {
        println!("> {}", l);
    }
    let caps: String = "hello world".split(' ').map(|w| {
        let mut c = w.chars();
        match c.next() {
            Some(f) => f.to_uppercase().collect::<String>() + c.as_str(),
            None => String::new(),
        }
    }).collect::<Vec<_>>().join(" ");
    println!("{}", caps);
    let bytes = "AZ".as_bytes();
    println!("{:?}", bytes);
    println!("{}", String::from_utf8(vec![104, 105]).unwrap());
    let mut chars: Vec<char> = "dcba".chars().collect();
    chars.sort();
    println!("{}", chars.iter().collect::<String>());
    println!("{}", "Hello".eq_ignore_ascii_case("hELLO"));
    println!("{:?}", "1 2 3".split(' ').map(|x| x.parse::<u32>().unwrap()).sum::<u32>());
    println!("{:>10}|{:<10}|{:^10}|", "right", "left", "center");
    println!("{:*^9}", "x");
    println!("{:?}", "tab\there \"q\"");
    println!("{}", 'x'.is_alphabetic());
    println!("{:?}", '9'.to_digit(10));
    println!("{}", "abc" < "abd");
    let s2 = s.clone();
    println!("{}", s == s2);
    println!("{}", s.chars().filter(|c| c.is_lowercase()).count());
    let mut owned = String::from("abc");
    owned.insert(0, '>');
    owned.truncate(3);
    let popped = owned.pop();
    println!("{} {:?}", owned, popped);
    println!("{}", "x".to_string() + "y" + &"z".to_string());
}
