use std::str::FromStr;
use toml_datetime::{Date, Datetime, Offset, Time};

fn main() {
    for s in [
        "1979-05-27T07:32:00Z",
        "1979-05-27T00:32:00.999999-07:00",
        "1979-05-27 07:32:00",
        "1979-05-27",
        "07:32:00",
        "07:32:00.5",
        "2024-02-29T23:59:59+05:30",
    ] {
        match Datetime::from_str(s) {
            Ok(d) => println!("{} -> {} date={:?} time={:?} offset={:?}", s, d, d.date, d.time, d.offset),
            Err(e) => println!("{} -> error {}", s, e),
        }
    }
    for s in ["1979-13-01", "1979-02-30", "25:00:00", "hello", "1979-05-27T07:32:00+25:00", "2023-02-29"] {
        println!("{:?}", Datetime::from_str(s).map_err(|e| e.to_string()));
    }
    let d = Datetime {
        date: Some(Date { year: 2000, month: 1, day: 2 }),
        time: Some(Time { hour: 3, minute: 4, second: 5, nanosecond: 600_000_000 }),
        offset: Some(Offset::Custom { minutes: -90 }),
    };
    println!("{}", d);
    println!("{}", Datetime { date: None, time: None, offset: None });
    println!("{}", Offset::Z);
    println!("{}", Date { year: 5, month: 6, day: 7 });
    println!("{}", Time { hour: 1, minute: 2, second: 3, nanosecond: 0 });
    let a = Datetime::from_str("2000-01-01").unwrap();
    println!("{} {}", a == Datetime::from_str("2000-01-01").unwrap(), a == d);
    println!("{:?}", a.to_string().parse::<Datetime>().map(|x| x.date));
}
