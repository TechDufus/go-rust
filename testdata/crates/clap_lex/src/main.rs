use clap_lex::RawArgs;
use std::ffi::OsStr;

fn main() {
    let raw = RawArgs::new(["prog", "--long=val", "--flag", "-abc", "-n5", "pos", "-", "--", "-x", "tail"]);
    let mut cursor = raw.cursor();
    println!("bin={:?}", raw.next_os(&mut cursor));
    while let Some(arg) = raw.next(&mut cursor) {
        if arg.is_escape() {
            println!("escape; rest={:?}", raw.remaining(&mut cursor).collect::<Vec<_>>());
            break;
        } else if arg.is_stdio() {
            println!("stdio");
        } else if let Some((long, value)) = arg.to_long() {
            println!("long {:?} value={:?}", long, value);
        } else if let Some(mut shorts) = arg.to_short() {
            let mut chars = Vec::new();
            while let Some(c) = shorts.next_flag() {
                chars.push(c);
                if shorts.is_negative_number() {
                    break;
                }
            }
            println!("shorts {:?} rest={:?}", chars, shorts.next_value_os());
        } else {
            println!("value {:?}", arg.to_value());
        }
    }
    let neg = RawArgs::new(["-12", "-1.5", "-a"]);
    let mut c = neg.cursor();
    while let Some(a) = neg.next(&mut c) {
        println!("{:?} {} {}", a.to_value_os(), a.is_negative_number(), a.is_long());
    }
    println!("{}", raw.peek(&raw.cursor()).is_some());
    let mut c = raw.cursor();
    raw.seek(&mut c, clap_lex::SeekFrom::End(0));
    println!("{}", raw.is_end(&c));
    println!("{:?}", OsStr::new("é").to_str());
}
