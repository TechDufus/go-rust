// `?` in a fn returning Poll: FromResidual exists only for Poll<Result<T, F>>
// and Poll<Option<Result<T, F>>> from a Result (E0277 otherwise); the valid
// look-alikes stay accepted.
use std::task::Poll;

fn opt(n: u32) -> Poll<Option<u32>> {
    let x = if n > 1 { Some(n) } else { None };
    Poll::Ready(Some(x? * 3))
}

fn res_plain(r: Result<u32, ()>) -> Poll<u32> {
    Poll::Ready(r?)
}

fn res_opt_plain(r: Result<u32, ()>) -> Poll<Option<u32>> {
    Poll::Ready(Some(r?))
}

fn ok_res(r: Result<u32, ()>) -> Poll<Result<u32, ()>> {
    Poll::Ready(Ok(r?))
}

fn ok_opt_res(r: Result<u32, ()>) -> Poll<Option<Result<u32, ()>>> {
    Poll::Ready(Some(Ok(r?)))
}

fn main() {
    let _ = (opt(1), res_plain(Ok(1)), res_opt_plain(Ok(1)), ok_res(Ok(1)), ok_opt_res(Ok(1)));
}
