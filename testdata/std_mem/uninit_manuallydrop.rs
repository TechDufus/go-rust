use std::mem::{self, ManuallyDrop, MaybeUninit};

struct Noisy(&'static str);

impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

#[derive(Debug, Default, Clone, Copy)]
struct Config {
    id: u32,
    ratio: f64,
    on: bool,
    tag: [u8; 3],
}

fn main() {
    // zeroed
    let c: Config = unsafe { mem::zeroed() };
    println!("{:?}", c);
    let n: u64 = unsafe { mem::zeroed() };
    let t: (u8, i16, f32) = unsafe { mem::zeroed() };
    let a = unsafe { mem::zeroed::<[u32; 4]>() };
    println!("{} {:?} {:?}", n, t, a);
    let p: *const u8 = unsafe { mem::zeroed() };
    let o: Option<&u8> = unsafe { mem::zeroed() };
    let oo: Option<Box<u8>> = unsafe { mem::zeroed() };
    println!("{} {:?} {:?}", p.is_null(), o, oo);

    // MaybeUninit
    let mut slot = MaybeUninit::<u32>::uninit();
    slot.write(77);
    println!("{}", unsafe { slot.assume_init() });
    let z = MaybeUninit::<Config>::zeroed();
    println!("{:?}", unsafe { z.assume_init() });
    let m = MaybeUninit::new(String::from("hello"));
    println!("{}", unsafe { m.assume_init_ref() });
    let s = unsafe { m.assume_init() };
    println!("{}", s.len());

    let mut arr: [MaybeUninit<u32>; 4] = unsafe { MaybeUninit::uninit().assume_init() };
    for (i, e) in arr.iter_mut().enumerate() {
        e.write(i as u32 * 10);
    }
    let arr: [u32; 4] = unsafe { mem::transmute(arr) };
    println!("{:?}", arr);

    let mut x = MaybeUninit::<i64>::uninit();
    unsafe {
        x.as_mut_ptr().write(-5);
        println!("{}", *x.as_ptr());
    }
    println!("{}", unsafe { x.assume_init() });

    // ManuallyDrop: no automatic drop
    {
        let _quiet = ManuallyDrop::new(Noisy("never dropped"));
        println!("quiet in scope");
    }
    let mut md = ManuallyDrop::new(Noisy("dropped by hand"));
    println!("{}", md.0);
    unsafe { ManuallyDrop::drop(&mut md) };
    let md2 = ManuallyDrop::new(Noisy("taken"));
    let inner = ManuallyDrop::into_inner(md2);
    println!("got {}", inner.0);
    drop(inner);
    let mut v = ManuallyDrop::new(vec![1, 2, 3]);
    v.push(4);
    println!("{} {:?}", v.len(), *v);
    let taken = unsafe { ManuallyDrop::take(&mut v) };
    println!("{:?}", taken);

    // forget
    mem::forget(Noisy("forgotten"));

    // needs_drop
    println!(
        "{} {} {} {} {}",
        mem::needs_drop::<u32>(),
        mem::needs_drop::<String>(),
        mem::needs_drop::<Noisy>(),
        mem::needs_drop::<ManuallyDrop<Noisy>>(),
        mem::needs_drop::<(u8, Vec<u8>)>()
    );
    println!("{} {} {}", mem::needs_drop::<[u8; 4]>(), mem::needs_drop::<Option<Box<u8>>>(), mem::needs_drop::<MaybeUninit<String>>());
    println!("end");
}
