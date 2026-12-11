// f32 literals round once from their decimal text (rust#32805): a value
// halfway between f32 neighbours after an f64 rounding stays correct.
fn const_mir() -> f32 {
    9007199791611905.0
}

fn main() {
    println!("{}", const_mir());
    println!("{}", 9007199791611905.0f32);
    let x: f32 = 16777217.0;
    println!("{} {}", x, 0.1f32 + 0.2f32);
    println!("{}", "9007199791611905.0".parse::<f32>().unwrap());
    println!("{:?}", [1.0000001f32, 3.4028235e38f32, 1.17549435e-38f32]);
}
