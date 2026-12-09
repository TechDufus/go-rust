// rem_euclid / div_euclid on signed, unsigned and float values (the
// remainder is never negative) and abs_diff across the full range.
fn main() {
    for (a, b) in [(7i32, 4i32), (-7, 4), (7, -4), (-7, -4), (0, 3)] {
        print!("{} {} | ", a.rem_euclid(b), a.div_euclid(b));
    }
    println!();
    for (a, b) in [(7u32, 4u32), (9, 3)] {
        print!("{} {} | ", a.rem_euclid(b), a.div_euclid(b));
    }
    println!();
    for (a, b) in [(7.5f64, 2.0f64), (-7.5, 2.0), (7.5, -2.0), (-7.5, -2.0)] {
        print!("{} {} | ", a.rem_euclid(b), a.div_euclid(b));
    }
    println!();
    println!("{} {} {}", 3u8.abs_diff(10), (-5i32).abs_diff(7), i8::MIN.abs_diff(i8::MAX));
    let y: i64 = -2021;
    println!("{}", y.rem_euclid(400));
}
