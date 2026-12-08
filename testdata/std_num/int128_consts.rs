// 128-bit constants wider than 64 bits: associated MIN/MAX, `const` items,
// literals in every base, and arithmetic on them (itoa's u128 formatting).
const M_HIGH: u128 = 76624777043294442917917351357515459181;
const NEG: i128 = -170141183460469231731687303715884105000;
const MASK: u128 = 0xffff_0000_0000_0000_0000_0000_0000_ffff;
const OCT: u128 = 0o7777777777777777777777777777;
const BIN: i128 = 0b1_0000000000000000000000000000000000000000000000000000000000000000;
const DEC0: u128 = 0000123;
const SUM: u128 = M_HIGH / 3 + 1;

fn mulhi(x: u128, y: u128) -> u128 {
    let x_lo = x as u64;
    let x_hi = (x >> 64) as u64;
    let y_lo = y as u64;
    let y_hi = (y >> 64) as u64;
    let carry = (u128::from(x_lo) * u128::from(y_lo)) >> 64;
    let m = u128::from(x_lo) * u128::from(y_hi) + carry;
    let high1 = m >> 64;
    let m_lo = m as u64;
    let high2 = (u128::from(x_hi) * u128::from(y_lo) + u128::from(m_lo)) >> 64;
    u128::from(x_hi) * u128::from(y_hi) + high1 + high2
}

fn main() {
    println!("{} {}", u128::MAX, u128::MIN);
    println!("{} {}", i128::MAX, i128::MIN);
    println!("{} {} {:#x}", M_HIGH, NEG, MASK);
    println!("{} {} {}", OCT, BIN, DEC0);
    println!("{}", SUM);
    println!("{}", mulhi(u128::MAX, M_HIGH) >> 51);
    println!("{}", 340282366920938463463374607431768211455u128 == u128::MAX);
    println!("{}", -170141183460469231731687303715884105728i128 == i128::MIN);
    let x: i128 = -18446744073709551617;
    println!("{} {}", x, x.wrapping_mul(3));
}
