// `match .. { .. }.map_err(|e: E| ..)`: the annotated closure parameter types
// the receiver's error, so a generic `E` of a call inside an arm (serde's
// `visitor.visit_none::<E>()` in toml_edit's deserialize_any) is that type.
trait MyError: Sized {
    fn custom(msg: &str) -> Self;
    fn invalid(what: &str) -> Self {
        MyError::custom(what)
    }
}

#[derive(Debug)]
struct Err1(String, u32);
impl MyError for Err1 {
    fn custom(msg: &str) -> Self {
        Err1(msg.to_string(), 0)
    }
}

fn none<E: MyError>() -> Result<u8, E> {
    Err(MyError::invalid("none"))
}

fn some<E: MyError>(v: u8) -> Result<u8, E> {
    Ok(v)
}

fn get(x: Option<u8>) -> Result<u8, Err1> {
    match x {
        None => none(),
        Some(v) => some(v),
    }
    .map_err(|mut e: Err1| {
        e.1 += 1;
        e
    })
}

fn main() {
    println!("{:?} {:?}", get(None), get(Some(3)));
}
