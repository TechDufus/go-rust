use anstream::adapter::{strip_str, WinconBytes};
use anstream::{AutoStream, ColorChoice, StripStream};
use std::io::Write;

fn main() {
    let colored = "\x1b[1;31merror\x1b[0m: \x1b[32mok\x1b[0m done";
    println!("{:?}", strip_str(colored).to_string());

    let mut never = AutoStream::new(Vec::new(), ColorChoice::Never);
    write!(never, "{}", colored).unwrap();
    println!("{:?}", String::from_utf8(never.into_inner()).unwrap());

    let mut always = AutoStream::new(Vec::new(), ColorChoice::Always);
    write!(always, "{}", colored).unwrap();
    println!("{:?}", String::from_utf8(always.into_inner()).unwrap());

    let mut strip = StripStream::new(Vec::new());
    strip.write_all(b"\x1b[4munder\x1b[m line\n").unwrap();
    strip.flush().unwrap();
    println!("{:?}", String::from_utf8(strip.into_inner()).unwrap());

    let mut split = StripStream::new(Vec::new());
    split.write_all(b"a\x1b[3").unwrap();
    split.write_all(b"1mb\x1b[0mc").unwrap();
    println!("{:?}", String::from_utf8(split.into_inner()).unwrap());

    let mut w = WinconBytes::new();
    let n = w.extract_next(b"hi\x1b[31m there").map(|(style, text)| (style.is_plain(), text)).count();
    println!("{}", n);
    let auto = AutoStream::never(std::io::stdout());
    println!("{:?}", auto.current_choice());
    let mut auto = auto.lock();
    writeln!(auto, "{}", "\x1b[7mreverse\x1b[0m plain").unwrap();
}
