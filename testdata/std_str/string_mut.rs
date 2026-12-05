use std::fmt::Write;

fn main() {
    let mut s = String::new();
    println!("{} {} {:?}", s.len(), s.capacity(), s);
    s.push('a');
    println!("{}", s.capacity());
    s.push_str("bcdefgh");
    println!("{} {}", s.len(), s.capacity());
    s.push('i');
    println!("{} {}", s.len(), s.capacity());
    s.push_str("0123456789012345678901234567");
    println!("{} {}", s.len(), s.capacity());
    let mut w = String::with_capacity(10);
    println!("{} {}", w.len(), w.capacity());
    w.push_str("hello");
    w.reserve(100);
    println!("{}", w.capacity() >= 105);
    w.shrink_to_fit();
    println!("{} {}", w.len(), w.capacity());
    println!("{}", String::from("abc").capacity());

    let mut t = String::from("héllo");
    println!("{:?}", t.pop());
    println!("{:?}", t.pop());
    println!("{}", t);
    t.insert(0, '>');
    t.insert(2, 'é');
    t.insert_str(1, "[]");
    println!("{}", t);
    println!("{}", t.remove(0));
    println!("{}", t.remove(1));
    println!("{}", t);
    t.truncate(100);
    println!("{}", t);
    t.truncate(2);
    println!("{:?}", t);
    t.clear();
    println!("{:?} {}", t, t.is_empty());
    println!("{:?}", t.pop());

    let mut r = String::from("a1b2c3d4");
    r.retain(|c| c.is_alphabetic());
    println!("{}", r);
    let mut d = String::from("hello world");
    let dr: String = d.drain(..6).collect();
    println!("{:?} {:?}", dr, d);
    let mut d2 = String::from("abcdef");
    d2.drain(1..=2);
    println!("{}", d2);
    let mut d3 = String::from("héllo");
    println!("{:?}", d3.drain(1..3).collect::<Vec<char>>());
    println!("{}", d3);

    let mut so = String::from("hello world");
    let tail = so.split_off(5);
    println!("{:?} {:?}", so, tail);
    let mut rr = String::from("hello world");
    rr.replace_range(0..5, "HOWDY");
    println!("{}", rr);
    rr.replace_range(..1, "");
    println!("{}", rr);
    rr.replace_range(4.., "!!");
    println!("{}", rr);

    let mut e = String::new();
    e.extend(['a', 'b', 'c']);
    e.extend(vec!["de", "f"]);
    e.extend("xyz".chars().rev());
    e.extend(vec![String::from("1"), String::from("2")]);
    e.extend(&['!', '?']);
    println!("{}", e);
    let col: String = vec!["x", "y", "z"].into_iter().collect();
    let col2: String = ['p', 'q'].iter().collect();
    let col3 = String::from_iter(vec!['m', 'n']);
    println!("{} {} {}", col, col2, col3);

    let mut f = String::new();
    write!(f, "{}-{:03}", "id", 7).unwrap();
    writeln!(f, " [{:>5}]", 1.5).unwrap();
    write!(&mut f, "{:?}", Some("x")).unwrap();
    f.write_str("!").unwrap();
    f.write_char('?').unwrap();
    println!("{:?}", f);

    let bytes = "héllo".to_string().into_bytes();
    println!("{:?}", bytes);
    println!("{:?}", String::from_utf8(bytes.clone()));
    println!("{:?}", String::from_utf8(vec![104, 105]));
    println!("{:?}", String::from_utf8(vec![0xff, 0x41]));
    println!("{:?}", String::from_utf8(vec![0x41, 0xe2, 0x82]));
    println!("{:?}", String::from_utf8(vec![0xe2, 0x28, 0xa1]));
    println!("{:?}", String::from_utf8(vec![0xf0, 0x90, 0x80, 0x41]));
    println!("{:?}", String::from_utf8(vec![0xed, 0xa0, 0x80]));
    match String::from_utf8(vec![b'o', b'k', 0xc0, b'x']) {
        Ok(_) => println!("ok"),
        Err(e) => {
            println!("{}", e);
            println!("{:?}", e);
            println!("{:#?}", e);
            println!("{:?} {:?}", e.utf8_error().valid_up_to(), e.utf8_error().error_len());
            println!("{:?}", e.into_bytes());
        }
    }
    match std::str::from_utf8(&[0x61, 0x62, 0xe2]) {
        Ok(v) => println!("{}", v),
        Err(e) => println!("{} | {:?} | {:?}", e, e, e.error_len()),
    }
    println!("{:?}", std::str::from_utf8(&[0x61, 0x62]));
    println!("{}", String::from_utf8_lossy(&[72, 105, 0xff, 33]));
    println!("{}", String::from_utf8_lossy(&[0xf0, 0x90, 0x80]));
    println!("{}", String::from_utf8_lossy(&[0xe2, 0x82, 0xac, 0xe2, 0x82]));
    println!("{}", String::from_utf8_lossy(b"plain").into_owned());

    let mut up = String::from("MiXeD");
    up.make_ascii_uppercase();
    println!("{}", up);
    up.make_ascii_lowercase();
    println!("{}", up);

    let a = String::from("abc");
    let b = a.clone() + "def";
    let mut c = b.clone();
    c += &a;
    c += "!";
    println!("{} {} {}", a, b, c);
    println!("{}", a < b);
    println!("{:?}", a.cmp(&b));
    let boxed: Box<str> = c.clone().into_boxed_str();
    println!("{} {}", boxed, boxed.len());
    let st: &str = &c;
    println!("{}", st.len());
    let s2: String = st.into();
    println!("{}", s2);
    println!("{:?}", String::from('c'));
    println!("{:?}", String::default());
}
