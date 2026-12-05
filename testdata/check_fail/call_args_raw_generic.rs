//~ E0505 E0502
fn two(_a: &mut Vec<i32>, _b: usize) {}
fn pair(_a: &i32, _b: &mut i32) {}
fn take(_a: &i32, _b: Box<i32>) {}
fn both(_a: &i32, _b: &i32) {}
fn gen_move<T>(x: T) -> T { let m = &x; let y = x; let _ = m; y }
fn gen_copy<T: Copy>(x: T) -> T { let m = &x; let y = x; let _ = m; y }
fn main() {
    let mut v = vec![1];
    two(&mut v, v.len());
    let mut a = 1;
    pair(&a, &mut a);
    let b = Box::new(1);
    take(&*b, b);
    both(&a, &a);
    let y = &a;
    let _q = &raw mut a;
    println!("{}", y);
    let mut w = 2;
    let z = &mut w;
    let _p = &raw const w;
    *z += 1;
    v.push(v.len() as i32);
}
