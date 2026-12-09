use chrono::{Datelike, Duration, NaiveDate, NaiveDateTime, NaiveTime, Timelike, Weekday};

fn main() {
    let d = NaiveDate::from_ymd_opt(2024, 2, 28).unwrap();
    let n = d + Duration::days(2);
    println!("{} {} {:?} {}", d, n, n.weekday(), n.ordinal());
    println!("{}", NaiveDate::from_ymd_opt(2023, 2, 29).is_none());
    let t = NaiveTime::from_hms_opt(23, 59, 30).unwrap();
    let dt = NaiveDateTime::new(d, t) + Duration::seconds(45);
    println!("{} {} {}", dt, dt.hour(), dt.minute());
    println!("{}", dt.format("%Y/%m/%d %H:%M:%S %a"));
    let p = NaiveDate::parse_from_str("2001-09-11", "%Y-%m-%d").unwrap();
    println!("{} {}", p, (d - p).num_days());
    println!("{}", Weekday::Mon.succ());
    let p2 = NaiveDateTime::parse_from_str("2020-01-01 00:00:00", "%Y-%m-%d %H:%M:%S").unwrap();
    println!("{} {}", p2.and_utc().timestamp(), p2.iso_week().week());
}
