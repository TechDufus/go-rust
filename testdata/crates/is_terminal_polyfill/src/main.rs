use is_terminal_polyfill::IsTerminal;
use std::fs::File;
use std::io::Write;

fn main() {
    let null = File::open("/dev/null").unwrap();
    println!("/dev/null: {}", null.is_terminal());

    let path = "/tmp/probe_is_terminal_polyfill.txt";
    let mut f = File::create(path).unwrap();
    f.write_all(b"data").unwrap();
    println!("file: {}", f.is_terminal());
    drop(f);
    let f = File::open(path).unwrap();
    println!("reopened: {}", f.is_terminal());
    std::fs::remove_file(path).unwrap();

    let dir = File::open("/tmp").unwrap();
    println!("dir: {}", dir.is_terminal());
    let lock = std::io::stdout().lock();
    let _ = lock.is_terminal();
    drop(lock);
    println!("done");
}
