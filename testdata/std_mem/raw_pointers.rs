use std::cell::UnsafeCell;
use std::ptr::{self, NonNull};

struct Counter {
    value: UnsafeCell<u32>,
}

impl Counter {
    fn new() -> Self {
        Counter { value: UnsafeCell::new(0) }
    }
    fn bump(&self) -> u32 {
        unsafe {
            *self.value.get() += 1;
            *self.value.get()
        }
    }
}

fn sum_raw(p: *const i32, n: usize) -> i32 {
    let mut total = 0;
    for i in 0..n {
        total += unsafe { *p.add(i) };
    }
    total
}

fn main() {
    // basics
    let mut x = 10;
    let p = &mut x as *mut i32;
    unsafe {
        *p += 1;
        ptr::write(p, ptr::read(p) * 2);
    }
    println!("{}", x);
    let null: *const i32 = ptr::null();
    println!("{} {}", null.is_null(), p.is_null());
    println!("{:?} {:?}", unsafe { null.as_ref() }, unsafe { p.as_ref() });

    // ptr::swap / replace
    let mut a = 1;
    let mut b = 2;
    unsafe { ptr::swap(&mut a, &mut b) };
    println!("{} {}", a, b);
    let old = unsafe { ptr::replace(&mut a, 99) };
    println!("{} {}", old, a);

    // pointer arithmetic over arrays, slices and Vecs
    let arr = [1, 2, 3, 4, 5];
    let ap = arr.as_ptr();
    println!("{} {} {}", unsafe { *ap }, unsafe { *ap.add(2) }, unsafe { *ap.offset(4) });
    println!("{}", sum_raw(ap, arr.len()));
    let end = unsafe { ap.add(arr.len()) };
    println!("{}", unsafe { end.offset_from(ap) });
    println!("{}", unsafe { *end.sub(1) });
    let v = vec![10, 20, 30];
    println!("{}", sum_raw(v.as_ptr(), v.len()));
    println!("{}", sum_raw(v[1..].as_ptr(), 2));

    let mut buf = [0u8; 4];
    let bp = buf.as_mut_ptr();
    for i in 0..4 {
        unsafe { bp.add(i).write(i as u8 + 1) };
    }
    println!("{:?}", buf);
    unsafe { ptr::swap(bp, bp.add(3)) };
    println!("{:?}", buf);

    // slice::from_raw_parts
    let s = unsafe { std::slice::from_raw_parts(ap.add(1), 3) };
    println!("{:?}", s);
    let mut data = vec![1, 2, 3, 4];
    let m = unsafe { std::slice::from_raw_parts_mut(data.as_mut_ptr(), 2) };
    m[0] = 100;
    m[1] = 200;
    println!("{:?}", data);

    // copy
    let src = [1, 2, 3];
    let mut dst = [0; 5];
    unsafe { ptr::copy_nonoverlapping(src.as_ptr(), dst.as_mut_ptr().add(1), 3) };
    println!("{:?}", dst);
    unsafe { ptr::copy(dst.as_ptr().add(1), dst.as_mut_ptr(), 4) };
    println!("{:?}", dst);

    // volatile
    let mut vol = 5u32;
    unsafe {
        ptr::write_volatile(&mut vol, 6);
        println!("{}", ptr::read_volatile(&vol));
    }

    // ptr::eq
    let q = &arr[0];
    println!("{} {}", ptr::eq(q, &arr[0]), ptr::eq(q, &arr[1]));
    println!("{}", ap == q as *const i32);

    // NonNull
    let mut val = 7i32;
    let mut nn = NonNull::from(&mut val);
    unsafe {
        *nn.as_mut() += 1;
        println!("{} {}", *nn.as_ref(), *nn.as_ptr());
    }
    println!("{:?}", NonNull::new(ptr::null_mut::<u8>()));
    println!("{}", NonNull::new(&mut val as *mut i32).is_some());
    let d = NonNull::<u64>::dangling();
    println!("{}", d == d);

    // UnsafeCell
    let c = Counter::new();
    println!("{} {} {}", c.bump(), c.bump(), c.bump());
    let mut cell = UnsafeCell::new(String::from("cell"));
    cell.get_mut().push('!');
    println!("{}", cell.into_inner());

    // Box round trip through a raw pointer
    let boxed = Box::new(String::from("boxed"));
    let raw = Box::into_raw(boxed);
    unsafe {
        (*raw).push_str("-raw");
        let back = Box::from_raw(raw);
        println!("{}", back);
    }

    // size_of_val
    let big = [0u16; 10];
    let sl: &[u16] = &big[2..7];
    println!("{} {} {}", std::mem::size_of_val(&big), std::mem::size_of_val(sl), std::mem::size_of_val("héllo"));
    println!("{} {}", std::mem::size_of_val(&1u8), std::mem::align_of_val(&1u64));
    let tuple = (1u8, 2u32);
    println!("{} {}", std::mem::size_of_val(&tuple), std::mem::size_of_val(&String::new()));
}
