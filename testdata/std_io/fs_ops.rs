use std::env;
use std::fs::{self, File};
use std::io::{BufRead, BufReader, ErrorKind, Read, Seek, SeekFrom, Write};
use std::path::{Path, PathBuf};

fn main() {
    let mut base: PathBuf = env::temp_dir();
    base.push("gorust_fs_ops_test_dir");
    let _ = fs::remove_dir_all(&base);

    // exists on missing path
    println!("exists_before={}", fs::exists(&base).unwrap());
    println!("missing_read={:?}", fs::read_to_string(&base).unwrap_err().kind());
    println!("missing_meta={:?}", fs::metadata(&base).unwrap_err().kind());
    println!("missing_rm_all={:?}", fs::remove_dir_all(&base).unwrap_err().kind());

    // create_dir + AlreadyExists error
    fs::create_dir(&base).unwrap();
    println!("exists_after_mkdir={}", fs::exists(&base).unwrap());
    println!("mkdir_dup={:?}", fs::create_dir(&base).unwrap_err().kind());

    // metadata on directory
    let dir_meta = fs::metadata(&base).unwrap();
    println!("dir_meta: is_dir={} is_file={}", dir_meta.is_dir(), dir_meta.is_file());

    // create_dir_all nested
    let nested = base.join("a").join("b").join("c");
    fs::create_dir_all(&nested).unwrap();
    // idempotent on existing dir
    fs::create_dir_all(&nested).unwrap();
    println!("nested_exists={}", fs::exists(&nested).unwrap());

    // write + read_to_string + read + metadata
    let f1 = base.join("hello.txt");
    fs::write(&f1, "hello, gorust!\nline 2").unwrap();
    println!("f1_str={:?}", fs::read_to_string(&f1).unwrap());
    let f1_bytes = fs::read(&f1).unwrap();
    println!("f1_bytes_len={}", f1_bytes.len());
    let f1_meta = fs::metadata(&f1).unwrap();
    println!(
        "f1_meta: is_file={} is_dir={} len={}",
        f1_meta.is_file(),
        f1_meta.is_dir(),
        f1_meta.len()
    );

    // write raw non-UTF-8 bytes + read + InvalidData on read_to_string
    let f_bin = base.join("bin.dat");
    let raw: [u8; 4] = [0xff, 0xfe, 0x00, 0x42];
    fs::write(&f_bin, &raw).unwrap();
    println!("f_bin_read={:?}", fs::read(&f_bin).unwrap());
    println!(
        "f_bin_utf8_err={:?}",
        fs::read_to_string(&f_bin).unwrap_err().kind()
    );

    // copy
    let f2 = base.join("copy.txt");
    let copied = fs::copy(&f1, &f2).unwrap();
    println!("copied={} content={:?}", copied, fs::read_to_string(&f2).unwrap());

    // canonicalize (with redundant ..)
    let dotdot = base.join("a").join("..").join("copy.txt");
    let canon = fs::canonicalize(&dotdot).unwrap();
    let canon_f2 = fs::canonicalize(&f2).unwrap();
    println!(
        "canon_eq={} canon_abs={} canon_name={:?}",
        canon == canon_f2,
        canon.is_absolute(),
        canon.file_name()
    );
    println!(
        "canon_missing={:?}",
        fs::canonicalize(base.join("nope")).unwrap_err().kind()
    );

    // rename
    let f3 = base.join("renamed.txt");
    fs::rename(&f2, &f3).unwrap();
    println!(
        "after_rename: f2={} f3={} content={:?}",
        fs::exists(&f2).unwrap(),
        fs::exists(&f3).unwrap(),
        fs::read_to_string(&f3).unwrap()
    );

    // remove_file (and error on directory)
    println!("rm_file_on_dir_err={}", fs::remove_file(&nested).is_err());
    fs::remove_file(&f3).unwrap();
    println!("f3_after_rm={}", fs::exists(&f3).unwrap());
    println!(
        "rm_missing={:?}",
        fs::remove_file(&f3).unwrap_err().kind() == ErrorKind::NotFound
    );

    // remove_dir (fails on non-empty, succeeds on empty)
    let a_dir = base.join("a");
    println!("rm_nonempty_dir_err={}", fs::remove_dir(&a_dir).is_err());
    fs::remove_dir(&nested).unwrap();
    println!("nested_after_rmdir={}", fs::exists(&nested).unwrap());

    // Path::new(&str) works as AsRef<Path>
    let s_path = f1.to_str().unwrap();
    let p_ref = Path::new(s_path);
    println!("via_path_exists={}", fs::exists(p_ref).unwrap());
    println!("via_str_len={}", fs::read(s_path).unwrap().len());

    // File::create + Write + sync_all + File::open + BufReader + Seek + set_len
    let f_io = base.join("stream.bin");
    {
        let mut wf = File::create(&f_io).unwrap();
        wf.write_all(&3.5_f32.to_le_bytes()).unwrap();
        wf.write_all(b"line1\nline2\n").unwrap();
        wf.flush().unwrap();
        wf.sync_all().unwrap();
        println!("wf_len={}", wf.metadata().unwrap().len());
    }
    println!("create_new_dup={:?}", File::create_new(&f_io).unwrap_err().kind());
    {
        let mut rf = File::open(&f_io).unwrap();
        let mut b4 = [0u8; 4];
        rf.read_exact(&mut b4).unwrap();
        println!("read_f32={}", f32::from_le_bytes(b4));
        let pos = rf.seek(SeekFrom::Start(4)).unwrap();
        let mut rdr = BufReader::new(rf);
        let mut line = String::new();
        rdr.read_line(&mut line).unwrap();
        println!("seek_pos={} line1={:?}", pos, line);
    }

    // remove_dir_all cleans up everything
    fs::remove_dir_all(&base).unwrap();
    println!("base_after_rm_all={}", fs::exists(&base).unwrap());
}
