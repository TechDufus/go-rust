use httpdate::{fmt_http_date, parse_http_date};

fn main() {
    let inputs = [
        "Sun, 06 Nov 1994 08:49:37 GMT",
        "Sunday, 06-Nov-94 08:49:37 GMT",
        "Sun Nov  6 08:49:37 1994",
        "Thu, 01 Jan 1970 00:00:00 GMT",
        "Wed, 21 Oct 2015 07:28:00 GMT",
    ];
    for s in inputs {
        let t = parse_http_date(s).unwrap();
        println!("{} => {}", s, fmt_http_date(t));
    }
    println!("bad={}", parse_http_date("not a date").is_err());
}
