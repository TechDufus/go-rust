fn takes_u8(x: u8) -> u8 { x }
fn takes_i64(x: i64) -> i64 { x * 2 }

struct Acc { total: u64 }

fn main() {
    let mut sum = 0;
    for i in 0..10u64 {
        sum += i;
    }
    println!("{}", sum);
    let a = 200;
    println!("{}", takes_u8(a));
    let big = 3_000_000_000i64;
    println!("{}", takes_i64(big));
    let mut acc = Acc { total: 0 };
    acc.total += 5;
    println!("{}", acc.total);
    let v: Vec<u8> = vec![1, 2, 3];
    let s: u32 = v.iter().map(|&x| x as u32).sum();
    println!("{}", s);
    let x = 2.5;
    let y: f32 = 1.5;
    println!("{}", x * 2.0);
    println!("{}", y * 3.0);
    let idx = 1;
    let arr = [10, 20, 30];
    println!("{}", arr[idx]);
    let neg: i32 = -5;
    println!("{}", neg.abs());
    let h: u16 = 65535;
    println!("{}", h as u32 + 1);
    let mixed = 1u8 as i32 - 2;
    println!("{}", mixed);
    let t: (i8, u64) = (-1, 1);
    println!("{:?}", t);
    let mut count = 0usize;
    count += 1;
    let half = count / 2;
    println!("{} {}", count, half);
    let f = 7 as f64 / 2.0;
    println!("{}", f);
    let shifted = 1u32 << 31;
    println!("{}", shifted);
    let m = i32::MAX - 1 + 1;
    println!("{}", m);
    let o: Option<u8> = Some(255);
    println!("{:?}", o);
    let parsed: Vec<i64> = vec!["4", "5"].iter().map(|s| s.parse().unwrap()).collect();
    println!("{:?}", parsed);
    let n: u32 = "42".parse().unwrap();
    println!("{}", n);
    let vals = [1.5f32, 2.25];
    println!("{:?}", vals);
}
