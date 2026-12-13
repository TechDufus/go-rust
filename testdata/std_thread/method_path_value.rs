// A std type's method named through a module-qualified path as a value
// (`opt.map(thread::JoinHandle::join)`, tokio's blocking pool) or called
// (`std::string::String::len(&s)`).
use std::thread;

mod sys {
    pub use std::thread::JoinHandle;
}

fn main() {
    let h = Some(thread::spawn(|| 40 + 2));
    let r = h.map(thread::JoinHandle::join);
    println!("{:?}", r.map(|x| x.unwrap()));
    let hs: Vec<thread::JoinHandle<u8>> = (0..3u8).map(|i| thread::spawn(move || i * 2)).collect();
    let out: Vec<u8> = hs.into_iter().map(sys::JoinHandle::join).map(Result::unwrap).collect();
    println!("{:?}", out);
    let s = String::from("abc");
    println!("{}", std::string::String::len(&s));
}
