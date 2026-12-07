use std::borrow::Cow;
use std::char;
use std::ffi::{OsStr, OsString};
use std::ops::{Bound, RangeBounds};
use std::os::unix::ffi::{OsStrExt, OsStringExt};
use std::rc::Rc;
use std::sync::Arc;

// 1. char::is_* and char::to_* as direct calls and callable function values
fn test_char_assoc() {
    assert!(char::is_whitespace(' '));
    assert!(!char::is_whitespace('a'));
    assert!(char::is_alphabetic('z'));
    assert!(char::is_alphanumeric('9'));
    assert!(char::is_numeric('7'));
    assert!(char::is_lowercase('a'));
    assert!(char::is_uppercase('Z'));
    assert!(char::is_control('\n'));
    assert!(char::is_ascii(&'a'));
    assert!(char::is_ascii_whitespace(&'\t'));
    assert!(char::is_ascii_alphabetic(&'B'));
    assert!(char::is_ascii_alphanumeric(&'5'));
    assert!(char::is_ascii_digit(&'3'));
    assert!(char::is_ascii_hexdigit(&'f'));
    assert!(char::is_ascii_lowercase(&'k'));
    assert!(char::is_ascii_uppercase(&'K'));
    assert!(char::is_ascii_punctuation(&'!'));
    assert!(char::is_ascii_graphic(&'~'));
    assert!(char::is_ascii_control(&'\x00'));
    assert_eq!(char::to_ascii_lowercase(&'Q'), 'q');
    assert_eq!(char::to_ascii_uppercase(&'q'), 'Q');
    assert_eq!(char::len_utf8('é'), 2);
    assert_eq!(char::len_utf16('😀'), 2);

    let ws_split: Vec<&str> = "alpha beta\tgamma".split(char::is_whitespace).collect();
    let nums: Vec<&str> = "a1b23c".matches(char::is_numeric).collect();
    let trimmed = "  hello  ".trim_matches(char::is_whitespace);
    let filtered: String = "a b c".chars().filter(|&x| !char::is_whitespace(x)).collect();
    println!("char: {:?} {:?} {:?} {:?}", ws_split, nums, trimmed, filtered);
}

// 2. RangeBounds on all Range types and (Bound, Bound)
fn describe_bounds<R: RangeBounds<i32>>(r: R) -> (Bound<i32>, Bound<i32>, bool) {
    (r.start_bound().cloned(), r.end_bound().cloned(), r.contains(&5))
}

fn test_range_bounds() {
    println!("r1: {:?}", describe_bounds(1..10));
    println!("r2: {:?}", describe_bounds(5..));
    println!("r3: {:?}", describe_bounds(..5));
    println!("r4: {:?}", describe_bounds(..=5));
    println!("r5: {:?}", describe_bounds(..));
    println!("r6: {:?}", describe_bounds(1..=5));
    println!("r7: {:?}", describe_bounds((Bound::Excluded(5), Bound::Included(10))));
}

// 3. ChunksExact::remainder / RChunksExact::remainder (+ _mut + into_remainder)
fn test_chunks_exact() {
    let data = [1, 2, 3, 4, 5, 6, 7];
    let mut ce = data.chunks_exact(3);
    let rem = ce.remainder();
    let chunks: Vec<&[i32]> = ce.collect();
    println!("ce: {:?} rem={:?}", chunks, rem);

    let rce = data.rchunks_exact(3);
    let rrem = rce.remainder();
    let rchunks: Vec<&[i32]> = rce.collect();
    println!("rce: {:?} rrem={:?}", rchunks, rrem);

    let mut mdata = [10, 20, 30, 40, 50];
    let mut cem = mdata.chunks_exact_mut(2);
    for c in &mut cem {
        c[0] += 1;
    }
    cem.into_remainder()[0] += 5;
    println!("cem: {:?}", mdata);

    let mut rmdata = [10, 20, 30, 40, 50];
    let mut rcem = rmdata.rchunks_exact_mut(2);
    for c in &mut rcem {
        c[1] += 2;
    }
    rcem.into_remainder()[0] += 7;
    println!("rcem: {:?}", rmdata);
}

// 4. [T] array/chunk methods + TryFrom<&[u8]> alongside user TryFrom + Cow<str> deref
struct MyVal(i32);
impl<const N: usize> TryFrom<MyVal> for [MyVal; N] {
    type Error = ();
    fn try_from(_: MyVal) -> Result<Self, ()> {
        Err(())
    }
}

fn test_slice_arrays_and_try_from() {
    let s = [1u8, 2, 3, 4, 5];
    println!(
        "arr: {:?} {:?} {:?} {:?}",
        s.as_array::<5>(),
        s.as_array::<4>(),
        s.first_chunk::<2>(),
        s.last_chunk::<2>()
    );
    println!(
        "split: {:?} {:?}",
        s.split_first_chunk::<2>(),
        s.split_last_chunk::<2>()
    );
    println!("chunks: {:?} {:?}", s.as_chunks::<2>(), s.as_rchunks::<2>());

    let mut ms = [10u8, 20, 30, 40, 50];
    if let Some(a) = ms.first_chunk_mut::<2>() {
        a[0] = 99;
    }
    if let Some((rest, last)) = ms.split_last_chunk_mut::<2>() {
        rest[1] = 88;
        last[1] = 77;
    }
    println!("mut_arr: {:?}", ms);

    let arr4: [u8; 4] = s[1..5].try_into().unwrap();
    let cow: Cow<'_, str> = Cow::Borrowed("42");
    let parsed: i32 = cow.parse().unwrap();
    println!("try_from={:?} cow_parse={}", arr4, parsed);
}

// 5. &Rc<Vec<T>>, &Arc<Vec<T>>, &Box<Vec<T>> auto-deref in intoIter
fn sum_slice(xs: &[i32]) -> i32 {
    let mut acc = 0;
    for x in xs {
        acc += *x;
    }
    acc
}

fn test_smart_ptr_into_iter() {
    let rv = Rc::new(vec![1, 2, 3, 4]);
    let av = Arc::new(vec![10, 20, 30]);
    let bv = Box::new(vec![5, 6, 7]);
    let mut sum_rc = 0;
    for x in &*rv {
        sum_rc += *x;
    }
    println!(
        "iter: rc_direct={} rc_coerce={} arc={} box={}",
        sum_rc,
        sum_slice(&rv),
        sum_slice(&av),
        sum_slice(&bv)
    );
}

// 6. Generic impl<T> param type propagation for Into<String> + Vec::splice
struct Wrapper<T> {
    items: Vec<(Vec<u8>, T)>,
}

impl<T> Wrapper<T> {
    fn insert_inner(&mut self, key: String, val: T) {
        self.items.push((key.into_bytes(), val));
    }
    fn insert(&mut self, key: impl Into<String>, val: T) {
        self.insert_inner(key.into(), val);
    }
}

fn test_generic_into_and_splice() {
    let mut w = Wrapper { items: Vec::new() };
    w.insert("/users/{id}", 7i32);
    let mut v = vec![1u8, 2, 3, 4, 5];
    let removed: Vec<u8> = v.splice(1..4, vec![9, 8]).collect();
    println!("wrap={:?} v={:?} removed={:?}", w.items, v, removed);
}

// 7. OsString / OsStr methods & std::os::unix::ffi::{OsStrExt, OsStringExt}
fn test_os_str() {
    let os: &OsStr = OsStr::new("hello");
    assert_eq!(os.to_str(), Some("hello"));
    assert_eq!(os.as_bytes(), b"hello");
    assert_eq!(os.as_encoded_bytes(), b"hello");
    assert!(!os.is_empty());
    assert_eq!(os.len(), 5);
    let lossy: Cow<'_, str> = os.to_string_lossy();
    assert_eq!(&*lossy, "hello");

    let mut owned: OsString = os.to_os_string();
    owned.push("_world");
    assert_eq!(owned.as_os_str().to_str(), Some("hello_world"));
    let from_bytes = OsStr::from_bytes(b"unix");
    let from_vec = OsString::from_vec(b"bytes".to_vec());
    let encoded = owned.clone().into_encoded_bytes();
    let vec_out = from_vec.into_vec();
    let as_str = owned.into_string().unwrap();
    println!(
        "os: {:?} {:?} {:?} {:?}",
        from_bytes.to_str(),
        as_str,
        encoded.len(),
        vec_out
    );
}

// 8. One-past-the-end raw pointer comparison, slice::from_raw_parts(end, 0), get_unchecked_mut
fn test_raw_ptr_bounds() {
    let buf = b"hello";
    let start = buf.as_ptr();
    let end = unsafe { start.add(buf.len()) };
    let mut cursor = start;
    let mut count = 0usize;
    while cursor < end {
        let _b = unsafe { *cursor };
        cursor = unsafe { cursor.add(1) };
        assert!(cursor <= end);
        count += 1;
    }
    assert!(cursor == end);
    let tail = unsafe { std::slice::from_raw_parts(cursor, end as usize - cursor as usize) };
    let tail_off = tail.as_ptr() as usize - start as usize;

    let mut arr = [10, 20, 30, 40];
    let sub = unsafe { arr.get_unchecked_mut(..2) };
    sub[1] = 25;
    println!("ptr: count={} tail_len={} tail_off={} arr={:?}", count, tail.len(), tail_off, arr);
}

// 9. Generic Result<T, E> unwrap propagation into FromStr::from_str fn value,
//    Box<str>::into_string vs OsString::into_string, and extension traits on OsString.
struct MiniArgs(Vec<OsString>);
impl MiniArgs {
    fn value_from_fn<T, E>(&self, f: fn(&str) -> Result<T, E>) -> Result<T, String>
    where
        E: std::fmt::Display,
    {
        f(self.0[0].to_str().unwrap()).map_err(|e| e.to_string())
    }
    fn value_from_str<T: std::str::FromStr>(&self) -> Result<T, String>
    where
        <T as std::str::FromStr>::Err: std::fmt::Display,
    {
        self.value_from_fn(std::str::FromStr::from_str)
    }
}

trait MyOsExt {
    fn upper_string(self) -> Result<String, String>;
}
impl MyOsExt for OsString {
    fn upper_string(self) -> Result<String, String> {
        self.into_string()
            .map(|s| s.to_uppercase())
            .map_err(|_| "bad utf8".to_string())
    }
}

fn test_from_str_fn_value_and_os_ext() {
    let args = MiniArgs(vec![OsString::from("42")]);
    let n: u32 = args.value_from_str().unwrap();
    let boxed: Box<str> = "boxed".into();
    let bs: String = boxed.into_string();
    let v: Vec<OsString> = ["hello"].into_iter().map(Into::into).collect();
    let up = v.into_iter().next().unwrap().upper_string().unwrap();
    println!("ext: n={} bs={} up={}", n, bs, up);
}

fn main() {
    test_char_assoc();
    test_range_bounds();
    test_chunks_exact();
    test_slice_arrays_and_try_from();
    test_smart_ptr_into_iter();
    test_generic_into_and_splice();
    test_os_str();
    test_raw_ptr_bounds();
    test_from_str_fn_value_and_os_ext();
}
