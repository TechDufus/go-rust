// Result::or (the error type may change) and Clone of a Result holding
// heap data on either side.
fn main() {
    let a: Result<i32, String> = Err("x".into());
    let b: Result<i32, String> = Ok(3);
    println!("{:?} {:?}", a.clone().or(Ok::<i32, String>(9)), b.clone().or(Ok::<i32, String>(9)));
    let c: Result<i32, u8> = a.clone().or(Err(7u8));
    println!("{:?} {:?}", c, b.or(Err::<i32, u8>(1)));
    let s: Result<String, String> = Ok("ok".to_string());
    let e: Result<String, Vec<u8>> = Err(vec![1, 2]);
    println!("{:?} {:?} {:?}", s.clone(), e.clone(), a.clone());
}
