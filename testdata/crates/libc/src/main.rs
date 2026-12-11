use std::ffi::{CStr, CString};
use std::mem;

fn main() {
    let s = CString::new("hello libc").unwrap();
    println!("{}", unsafe { libc::strlen(s.as_ptr()) });
    println!("{} {}", unsafe { libc::abs(-42) }, unsafe { libc::labs(-1_000_000_000_000) });
    println!("{} {}", unsafe { libc::toupper('a' as i32) as u8 as char }, unsafe { libc::isdigit('7' as i32) != 0 });
    let a = [1u8, 2, 3, 4];
    let b = [1u8, 2, 3, 5];
    println!("{}", unsafe { libc::memcmp(a.as_ptr().cast(), b.as_ptr().cast(), 4) } < 0);
    println!("{}", unsafe { libc::atoi(CString::new("1234xyz").unwrap().as_ptr()) });
    println!("{}", unsafe { libc::strtol(CString::new("ff").unwrap().as_ptr(), std::ptr::null_mut(), 16) });
    println!("{} {} {} {}", libc::EPERM, libc::ENOENT, libc::EINVAL, libc::EAGAIN);
    println!("{} {} {}", libc::O_RDONLY, libc::O_WRONLY, libc::O_RDWR);
    println!("{} {} {}", libc::SIGINT, libc::SIGKILL, libc::SIGTERM);
    println!("{} {} {}", libc::STDIN_FILENO, libc::STDOUT_FILENO, libc::STDERR_FILENO);
    println!("{} {}", libc::PROT_READ | libc::PROT_WRITE, libc::MAP_PRIVATE | libc::MAP_ANONYMOUS);
    println!("{} {}", mem::size_of::<libc::timespec>(), mem::size_of::<libc::c_long>());
    println!("{} {}", mem::size_of::<libc::sockaddr_in>(), mem::size_of::<libc::pid_t>());
    println!("{}", mem::size_of::<libc::c_int>() + mem::size_of::<libc::size_t>());
    println!("{}", libc::PATH_MAX);

    let msg = unsafe { CStr::from_ptr(libc::strerror(libc::ENOENT)) };
    println!("{}", msg.to_str().unwrap());

    unsafe {
        let p = libc::malloc(16) as *mut u8;
        libc::memset(p.cast(), 0xAB, 16);
        let sum: u32 = (0..16).map(|i| *p.add(i) as u32).sum();
        println!("{}", sum);
        let q = libc::realloc(p.cast(), 32) as *mut u8;
        println!("{}", *q.add(15));
        libc::free(q.cast());
    }
    let mut buf = [0 as libc::c_char; 16];
    unsafe { libc::strcpy(buf.as_mut_ptr(), s.as_ptr()) };
    println!("{:?}", unsafe { CStr::from_ptr(buf.as_ptr()) });
    println!("{}", unsafe { libc::getpid() } > 0);
    let w = b"written via libc write\n";
    let n = unsafe { libc::write(libc::STDOUT_FILENO, w.as_ptr().cast(), w.len()) };
    println!("{}", n);
    let mut st: libc::stat = unsafe { mem::zeroed() };
    let path = CString::new("/").unwrap();
    let rc = unsafe { libc::stat(path.as_ptr(), &mut st) };
    println!("{} {}", rc, st.st_mode & libc::S_IFMT == libc::S_IFDIR);
    let mut tm: libc::tm = unsafe { mem::zeroed() };
    let t: libc::time_t = 86400 * 365;
    unsafe { libc::gmtime_r(&t, &mut tm) };
    println!("{} {} {}", tm.tm_year, tm.tm_mon, tm.tm_mday);
}
