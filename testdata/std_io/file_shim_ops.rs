// std::fs::File over a file descriptor: set_len, stream_position / rewind,
// read after write on a create_new handle, metadata, Debug naming the path
// and access mode; io::Error kinds from the OS (NotFound, AlreadyExists);
// PathBuf::push with relative, absolute and empty components.
use std::fs::{self, File};
use std::io::{ErrorKind, Read, Seek, SeekFrom, Write};
use std::path::PathBuf;

fn main() {
    let mut p = PathBuf::from("a");
    p.push("b");
    println!("{}", p.display());
    p.push("");
    println!("{}", p.display());
    p.push("/abs/c");
    println!("{}", p.display());

    let mut path = std::env::temp_dir();
    path.push("gorust_file_shim_ops.bin");
    let _ = fs::remove_file(&path);
    println!("open_missing={:?}", File::open(&path).unwrap_err().kind());
    {
        let mut f = File::create_new(&path).unwrap();
        f.write_all(b"hello world").unwrap();
        println!("pos={}", f.stream_position().unwrap());
        f.set_len(5).unwrap();
        f.rewind().unwrap();
        let mut s = String::new();
        f.read_to_string(&mut s).unwrap();
        println!("after_set_len={:?} len={}", s, f.metadata().unwrap().len());
        let end = f.seek(SeekFrom::End(-2)).unwrap();
        let mut two = [0u8; 2];
        f.read_exact(&mut two).unwrap();
        println!("end={} tail={:?}", end, std::str::from_utf8(&two).unwrap());
        let dbg = format!("{:?}", f);
        println!("debug_has_path={} rw={}", dbg.contains("gorust_file_shim_ops.bin"), dbg.contains("read: true, write: true"));
    }
    println!("create_new_dup={:?}", File::create_new(&path).unwrap_err().kind() == ErrorKind::AlreadyExists);
    let ro = File::open(&path).unwrap();
    println!("ro_debug={}", format!("{:?}", ro).contains("read: true, write: false"));
    drop(ro);
    fs::remove_file(&path).unwrap();
    println!("gone={}", !path.exists());
}
