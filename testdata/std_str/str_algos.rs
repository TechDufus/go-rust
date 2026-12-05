fn is_palindrome(s: &str) -> bool {
    let cleaned: Vec<char> = s.chars().filter(|c| c.is_alphanumeric()).map(|c| c.to_ascii_lowercase()).collect();
    cleaned.iter().eq(cleaned.iter().rev())
}

fn rle(s: &str) -> String {
    let mut out = String::new();
    let mut chars = s.chars().peekable();
    while let Some(c) = chars.next() {
        let mut n = 1;
        while chars.peek() == Some(&c) {
            chars.next();
            n += 1;
        }
        out.push_str(&n.to_string());
        out.push(c);
    }
    out
}

fn unrle(s: &str) -> String {
    let mut out = String::new();
    let mut num = String::new();
    for c in s.chars() {
        if c.is_ascii_digit() {
            num.push(c);
        } else {
            let n: usize = num.parse().unwrap();
            out.push_str(&c.to_string().repeat(n));
            num.clear();
        }
    }
    out
}

fn caesar(s: &str, k: u8) -> String {
    s.chars()
        .map(|c| match c {
            'a'..='z' => ((c as u8 - b'a' + k) % 26 + b'a') as char,
            'A'..='Z' => ((c as u8 - b'A' + k) % 26 + b'A') as char,
            _ => c,
        })
        .collect()
}

fn word_freq(text: &str) -> Vec<(String, usize)> {
    let mut v: Vec<(String, usize)> = Vec::new();
    for w in text.split(|c: char| !c.is_alphabetic()).filter(|w| !w.is_empty()) {
        let lw = w.to_lowercase();
        match v.iter().position(|(k, _)| *k == lw) {
            Some(i) => v[i].1 += 1,
            None => v.push((lw, 1)),
        }
    }
    v.sort_by(|a, b| b.1.cmp(&a.1).then(a.0.cmp(&b.0)));
    v
}

fn is_anagram(a: &str, b: &str) -> bool {
    let mut x: Vec<char> = a.chars().collect();
    let mut y: Vec<char> = b.chars().collect();
    x.sort_unstable();
    y.sort_unstable();
    x == y
}

fn longest_common_prefix(words: &[&str]) -> String {
    if words.is_empty() {
        return String::new();
    }
    let first = words[0];
    let mut end = first.len();
    for w in &words[1..] {
        end = end.min(first.bytes().zip(w.bytes()).take_while(|(a, b)| a == b).count());
    }
    first[..end].to_string()
}

fn to_title(s: &str) -> String {
    s.split_whitespace()
        .map(|w| {
            let mut c = w.chars();
            match c.next() {
                Some(f) => f.to_uppercase().chain(c.flat_map(|x| x.to_lowercase())).collect::<String>(),
                None => String::new(),
            }
        })
        .collect::<Vec<_>>()
        .join(" ")
}

fn snake_to_camel(s: &str) -> String {
    let mut out = String::new();
    let mut up = false;
    for c in s.chars() {
        if c == '_' {
            up = true;
        } else if up {
            out.extend(c.to_uppercase());
            up = false;
        } else {
            out.push(c);
        }
    }
    out
}

fn camel_to_snake(s: &str) -> String {
    let mut out = String::new();
    for (i, c) in s.char_indices() {
        if c.is_uppercase() {
            if i > 0 {
                out.push('_');
            }
            out.extend(c.to_lowercase());
        } else {
            out.push(c);
        }
    }
    out
}

fn bin(n: u32) -> String {
    if n == 0 {
        return "0".into();
    }
    let mut digits = Vec::new();
    let mut m = n;
    while m > 0 {
        digits.push(char::from_digit(m % 2, 2).unwrap());
        m /= 2;
    }
    digits.iter().rev().collect()
}

fn hex_encode(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{:02x}", b)).collect()
}

fn hex_decode(s: &str) -> Vec<u8> {
    let mut out = Vec::new();
    let mut i = 0;
    while i < s.len() {
        out.push(u8::from_str_radix(&s[i..i + 2], 16).unwrap());
        i += 2;
    }
    out
}

fn main() {
    println!("{} {}", is_palindrome("A man, a plan, a canal: Panama"), is_palindrome("hello"));
    println!("{}", rle("aaabccdddd"));
    println!("{}", unrle(&rle("aaabccdddd")));
    println!("{}", caesar("Hello, World!", 3));
    println!("{}", caesar(&caesar("Hello, World!", 3), 23));
    println!("{:?}", word_freq("the cat and The dog and THE bird"));
    println!("{} {}", is_anagram("listen", "silent"), is_anagram("abc", "abd"));
    println!("{:?}", longest_common_prefix(&["flower", "flow", "flight"]));
    println!("{:?}", longest_common_prefix(&["dog", "racecar"]));
    println!("{}", to_title("hELLO wORLD from rust"));
    println!("{}", snake_to_camel("this_is_snake_case"));
    println!("{}", camel_to_snake("thisIsCamelCase"));
    println!("{} {} {}", bin(0), bin(5), bin(1023));
    println!("{}", hex_encode(b"Hi!\xff"));
    println!("{:?}", hex_decode("48692100ff"));
    println!("{}", String::from_utf8(hex_decode("68656c6c6f")).unwrap());

    let text = "line one\nline two\n\nline four";
    for (n, l) in text.lines().enumerate().filter(|(_, l)| !l.is_empty()) {
        println!("{:>2}: {}", n + 1, l);
    }
    let longest = text.lines().max_by_key(|l| l.len()).unwrap();
    println!("{}", longest);
    let vowels = text.chars().filter(|c| "aeiou".contains(*c)).count();
    println!("{}", vowels);
    let mut chars: Vec<char> = "hello world".chars().collect();
    chars.sort();
    chars.dedup();
    println!("{}", chars.into_iter().collect::<String>());
    let s = String::from("hello");
    let r: String = s.chars().rev().collect();
    println!("{}", r);
    let mut counts = [0usize; 26];
    for b in "mississippi".bytes() {
        counts[(b - b'a') as usize] += 1;
    }
    let summary: Vec<String> = counts
        .iter()
        .enumerate()
        .filter(|(_, &n)| n > 0)
        .map(|(i, n)| format!("{}{}", (b'a' + i as u8) as char, n))
        .collect();
    println!("{}", summary.join(","));
    let bytes = "abc".as_bytes();
    let mut sum = 0u32;
    for i in 0..bytes.len() {
        sum = sum * 31 + bytes[i] as u32;
    }
    println!("{}", sum);
    let long = "xyz".repeat(100);
    let mut acc = 0usize;
    for i in 0..long.len() {
        acc += long.as_bytes()[i] as usize;
    }
    println!("{}", acc);
    let mut it = "a=1&b=2&c".split('&').map(|kv| kv.split_once('=').unwrap_or((kv, "")));
    println!("{:?} {:?} {:?} {:?}", it.next(), it.next(), it.next(), it.next());
    let mut chs = "hello".chars();
    chs.next();
    chs.next_back();
    println!("{:?} {}", chs.as_str(), chs.clone().count());
    let pad = format!("{:<8}|{:>8}|{:^8}|", "ab", "cd", "ef");
    println!("{}", pad);
    let table = [("apple", 1.5), ("kiwi", 22.25)];
    for (n, p) in table {
        println!("{:<8}{:>8.2}", n, p);
    }
    println!("{}", "=".repeat(16));
    println!("{}", i32::from_str_radix("-1010", 2).unwrap());
    println!("{}", "9".parse::<u8>().unwrap() + "1".parse::<u8>().unwrap());
}
