// Borrowed constant rvalues are promoted to statics: `&(42,).0`, `&5`,
// `&(7, 'x')` and `&CONST[i]` may be returned as `&'static`, and one
// promotion site yields the same address each time.
const ALL_THE_NUMS: [u32; 1] = [1];

fn array(i: usize) -> &'static u32 {
    &ALL_THE_NUMS[i]
}

fn tuple_field() -> &'static u32 {
    &(42,).0
}

fn five() -> &'static i64 {
    &5
}

fn pair() -> &'static (u8, char) {
    &(7, 'x')
}

const fn short_weekdays() -> &'static [&'static str] {
    &["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"]
}

fn squares() -> &'static [u32] {
    &[1, 4, 9]
}

fn main() {
    println!("{} {}", tuple_field(), array(0));
    let a = five();
    let b = five();
    println!("{} {}", a, std::ptr::eq(a, b));
    println!("{:?}", pair());
    for _ in 0..3 {
        print!("{} ", tuple_field() + 1);
    }
    println!();
    // A `&[_]` binding whose element type comes from a later pattern is
    // not promoted with a placeholder type.
    let x: &[_] = &[1, 2, 3];
    match x {
        &[p, q, ref r @ ..] => {
            let expected: &[_] = &[3];
            println!("{} {} {}", p, q, r == expected);
        }
        _ => unreachable!(),
    }
    let w = short_weekdays();
    println!("{} {} {}", w[4], w.len(), squares().iter().sum::<u32>());
}
