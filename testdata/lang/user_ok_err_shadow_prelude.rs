// User items named `Ok` / `Err` shadow the prelude Result variants: `Ok(7)`
// builds the user tuple struct, and patterns name the right type.
#[derive(Debug)]
struct Err {
    kind: u8,
}
#[derive(Debug)]
struct Ok(u32);

fn f(x: u8) -> Result<Ok, Err> {
    if x > 1 { Result::Err(Err { kind: x }) } else { Result::Ok(Ok(7)) }
}

fn main() {
    match f(3) {
        Result::Err(Err { kind }) => println!("err {}", kind),
        Result::Ok(Ok(n)) => println!("ok {}", n),
    }
    if let Result::Ok(Ok(n)) = f(0) {
        println!("ok {}", n);
    }
    let e = Err { kind: 9 };
    let Err { kind } = e;
    println!("{}", kind);
}
