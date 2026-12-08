use subtle::{Choice, ConditionallySelectable, ConstantTimeEq, CtOption};

fn main() {
    let a = b"secret-token-1234";
    let b = b"secret-token-1234";
    let c = b"secret-token-1235";
    println!("eq1={} eq2={}", bool::from(a.ct_eq(b)), bool::from(a.ct_eq(c)));
    let x: u32 = u32::conditional_select(&100, &200, Choice::from(1));
    let y: u32 = u32::conditional_select(&100, &200, Choice::from(0));
    let mut p = 42u64;
    let mut q = 99u64;
    u64::conditional_swap(&mut p, &mut q, Choice::from(1));
    let opt = CtOption::new(777u32, Choice::from(1));
    let none = CtOption::new(777u32, Choice::from(0));
    println!("sel=({},{}) swap=({},{}) opt=({:?},{:?})", x, y, p, q, Option::<u32>::from(opt), Option::<u32>::from(none));
}
