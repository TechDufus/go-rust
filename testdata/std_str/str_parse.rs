use std::num::IntErrorKind;
use std::str::FromStr;

fn p<T: FromStr>(s: &str) -> Result<T, T::Err> {
    s.parse::<T>()
}

fn main() {
    println!("{:?}", "42".parse::<i32>());
    println!("{:?}", "-42".parse::<i32>());
    println!("{:?}", "+42".parse::<i32>());
    println!("{:?}", "".parse::<i32>());
    println!("{:?}", "-".parse::<i32>());
    println!("{:?}", "+".parse::<i32>());
    println!("{:?}", " 1".parse::<i32>());
    println!("{:?}", "1 ".parse::<i32>());
    println!("{:?}", "1_000".parse::<i32>());
    println!("{:?}", "0x10".parse::<i32>());
    println!("{:?}", "12a".parse::<i32>());
    println!("{:?}", "٣".parse::<i32>());
    println!("{:?}", "2147483647".parse::<i32>());
    println!("{:?}", "2147483648".parse::<i32>());
    println!("{:?}", "-2147483648".parse::<i32>());
    println!("{:?}", "-2147483649".parse::<i32>());
    println!("{:?}", "255".parse::<u8>());
    println!("{:?}", "256".parse::<u8>());
    println!("{:?}", "-1".parse::<u8>());
    println!("{:?}", "-0".parse::<u8>());
    println!("{:?}", "+0".parse::<u8>());
    println!("{:?}", "99999999999x".parse::<u8>());
    println!("{:?}", "9x9999999999".parse::<u8>());
    println!("{:?}", "-128".parse::<i8>());
    println!("{:?}", "-129".parse::<i8>());
    println!("{:?}", "127".parse::<i8>());
    println!("{:?}", "128".parse::<i8>());
    println!("{:?}", "65535".parse::<u16>());
    println!("{:?}", "-32768".parse::<i16>());
    println!("{:?}", "4294967295".parse::<u32>());
    println!("{:?}", "18446744073709551615".parse::<u64>());
    println!("{:?}", "18446744073709551616".parse::<u64>());
    println!("{:?}", "-9223372036854775808".parse::<i64>());
    println!("{:?}", "9223372036854775808".parse::<i64>());
    println!("{:?}", "340282366920938463463374607431768211455".parse::<u128>());
    println!("{:?}", "340282366920938463463374607431768211456".parse::<u128>());
    println!("{:?}", "-170141183460469231731687303715884105728".parse::<i128>());
    println!("{:?}", "-170141183460469231731687303715884105729".parse::<i128>());
    println!("{:?}", "170141183460469231731687303715884105728".parse::<i128>());
    println!("{:?}", "123".parse::<usize>());
    println!("{:?}", "-123".parse::<isize>());
    println!("{:?}", "00000000000000000000000000000000000000000000001".parse::<u8>());

    match "abc".parse::<i32>() {
        Ok(v) => println!("ok {}", v),
        Err(e) => println!("err: {} / {:?}", e, e),
    }
    match "".parse::<u64>() {
        Ok(v) => println!("ok {}", v),
        Err(e) => println!("err: {} / {:?}", e, e),
    }
    match "300".parse::<u8>() {
        Ok(v) => println!("ok {}", v),
        Err(e) => println!("err: {} / {:?} / {:?}", e, e, e.kind()),
    }
    match "-300".parse::<i8>() {
        Ok(v) => println!("ok {}", v),
        Err(e) => println!("err: {} / {:?}", e, e.kind()),
    }
    if let Err(e) = "x".parse::<i32>() {
        println!("{}", *e.kind() == IntErrorKind::InvalidDigit);
        println!("{:#?}", e);
        println!("{}", e.to_string());
    }
    println!("{:?}", i32::from_str_radix("ff", 16));
    println!("{:?}", i32::from_str_radix("-FF", 16));
    println!("{:?}", u8::from_str_radix("101", 2));
    println!("{:?}", u8::from_str_radix("102", 2));
    println!("{:?}", i64::from_str_radix("zz", 36));
    println!("{:?}", u32::from_str_radix("777", 8));
    println!("{:?}", u128::from_str_radix("ffffffffffffffffffffffffffffffff", 16));
    println!("{:?}", i32::from_str("77"));
    println!("{:?}", u16::from_str("-7"));

    // floats
    println!("{:?}", "3.14".parse::<f64>());
    println!("{:?}", "-0.5".parse::<f64>());
    println!("{:?}", "+.5".parse::<f64>());
    println!("{:?}", "5.".parse::<f64>());
    println!("{:?}", "1e3".parse::<f64>());
    println!("{:?}", "1E-3".parse::<f64>());
    println!("{:?}", "1e".parse::<f64>());
    println!("{:?}", ".".parse::<f64>());
    println!("{:?}", "".parse::<f64>());
    println!("{:?}", "abc".parse::<f64>());
    println!("{:?}", " 1.0".parse::<f64>());
    println!("{:?}", "1.0f".parse::<f64>());
    println!("{:?}", "1_0.0".parse::<f64>());
    println!("{:?}", "inf".parse::<f64>());
    println!("{:?}", "-Infinity".parse::<f64>());
    println!("{:?}", "NaN".parse::<f64>().map(|x| x.is_nan()));
    println!("{:?}", "1e400".parse::<f64>());
    println!("{:?}", "-1e400".parse::<f64>());
    println!("{:?}", "1e-400".parse::<f64>());
    println!("{:?}", "0.1".parse::<f32>());
    println!("{:?}", "16777217".parse::<f32>());
    println!("{:?}", "3.4028236e38".parse::<f32>());
    println!("{:?}", "1e39".parse::<f32>());
    println!("{:?}", "123456789012345678901234567890".parse::<f64>());
    println!("{:?}", "42".parse::<f64>());
    match "x1".parse::<f64>() {
        Err(e) => println!("{} | {:?}", e, e),
        _ => {}
    }
    match "".parse::<f32>() {
        Err(e) => println!("{} | {:?}", e, e),
        _ => {}
    }

    // bool / char / String
    println!("{:?} {:?} {:?}", "true".parse::<bool>(), "false".parse::<bool>(), "True".parse::<bool>());
    match "yes".parse::<bool>() {
        Err(e) => println!("{} | {:?}", e, e),
        _ => {}
    }
    println!("{:?} {:?} {:?}", "x".parse::<char>(), "é".parse::<char>(), "".parse::<char>());
    match "ab".parse::<char>() {
        Err(e) => println!("{} | {:?}", e, e),
        _ => {}
    }
    match "".parse::<char>() {
        Err(e) => println!("{} | {:?}", e, e),
        _ => {}
    }
    println!("{:?}", "hello".parse::<String>());

    // inferred targets
    let a: u8 = "200".parse().unwrap();
    let b: f64 = "2.5".parse().unwrap();
    let c: i64 = "-9000000000".parse().unwrap();
    println!("{} {} {}", a, b, c);
    let v: Vec<i32> = "1 2 3 4".split(' ').map(|x| x.parse().unwrap()).collect();
    println!("{:?}", v);
    let r: Result<Vec<u8>, _> = "1,2,300".split(',').map(|x| x.parse::<u8>()).collect();
    println!("{:?}", r);
    let r: Result<Vec<u8>, _> = "1,2,3".split(',').map(|x| x.parse::<u8>()).collect();
    println!("{:?}", r);
    println!("{:?}", p::<i32>("12"));
    println!("{:?}", p::<f64>("1.5"));
    println!("{:?}", p::<u8>("-1"));
    let n = "12".parse::<i32>().unwrap_or(0) + "zz".parse::<i32>().unwrap_or(-1);
    println!("{}", n);
    println!("{}", "7".parse::<u32>().is_ok() && "x".parse::<u32>().is_err());
    let total: i32 = ["1", "2", "x", "4"].iter().filter_map(|s| s.parse::<i32>().ok()).sum();
    println!("{}", total);
}
