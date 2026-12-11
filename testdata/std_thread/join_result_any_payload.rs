// std::thread::Result<T> is Result<T, Box<dyn Any + Send>>: a joined panic's
// payload passes through user signatures naming either form, and its Debug
// is `Any { .. }`, nested too.
use std::any::Any;
use std::thread;

fn run(fail: bool) -> thread::Result<u32> {
    thread::spawn(move || {
        if fail {
            panic!("boom");
        }
        7
    })
    .join()
}

fn keep(r: thread::Result<u32>) -> Result<u32, Box<dyn Any + Send>> {
    r.map(|v| v + 1)
}

fn main() {
    println!("{:?}", run(false));
    let e = keep(run(true));
    println!("{}", e.is_err());
    println!("{:?}", e);
}
