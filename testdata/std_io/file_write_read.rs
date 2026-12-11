// std::fs::File writes (write / write_all / flush) are visible to a later
// open of the same path, and read_to_string / read_to_end append the rest
// of the file to the buffer and return the number of bytes read.
use std::fs::File;
use std::io::{Read, Write};

fn main() {
    let path = "/tmp/gorust_testdata_file_write_read.txt";
    let mut f = File::create(path).unwrap();
    f.write_all(b"hello ").unwrap();
    let n = f.write(b"world").unwrap();
    f.write_all(b"").unwrap();
    f.flush().unwrap();
    println!("wrote {}", n);
    drop(f);

    let mut s = String::from(">");
    let got = File::open(path).unwrap().read_to_string(&mut s).unwrap();
    println!("{} {:?}", got, s);

    let mut v: Vec<u8> = vec![b'#'];
    let mut r = File::open(path).unwrap();
    let got = r.read_to_end(&mut v).unwrap();
    println!("{} {:?}", got, v);
    println!("again {}", r.read_to_end(&mut v).unwrap());

    std::fs::remove_file(path).unwrap();
}
