// `o.err().map(Result::Err).unwrap()` returned (tokio's try_join!): the
// ctor's Ok type is fixed only by the function's return type.
use std::task::Poll;

fn first_err(o: Option<Result<u32, String>>) -> Poll<Result<(u32, u32), String>> {
    if let Some(Err(_)) = &o {
        return Poll::Ready(o.expect("x").err().map(Result::Err).unwrap());
    }
    Poll::Ready(Ok((o.unwrap().unwrap(), 2)))
}

fn plain(r: Result<u8, String>) -> Result<Vec<u8>, String> {
    if r.is_err() {
        return r.err().map(Err).unwrap();
    }
    Ok(vec![r.unwrap()])
}

fn main() {
    println!("{:?}", first_err(Some(Err("bad".into()))));
    println!("{:?}", first_err(Some(Ok(1))));
    println!("{:?}", plain(Err("e".into())));
    println!("{:?}", plain(Ok(3)));
}
