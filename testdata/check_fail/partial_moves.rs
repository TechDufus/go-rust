//~ E0382
// Moving a field out of a local leaves the other fields usable; a later use
// of the moved field or of the whole local is E0382.
struct S { name: String, n: u8 }
struct Pair(String, String);
fn take(_: String) {}
fn main() {
    let x = (String::new(), 1);
    let _y = x.0;
    let _z = x.0;
    let s = S { name: String::new(), n: 1 };
    take(s.name);
    let _t = &s;
    let p = Pair(String::new(), String::new());
    let _a = p.0;
    drop(p);
    // fine: other fields, Copy fields, reinitialized fields, whole reassign
    let q = S { name: String::new(), n: 2 };
    let _m = q.name;
    let _ = q.n;
    let mut r = S { name: String::new(), n: 3 };
    let _o = r.name;
    r.name = String::from("again");
    let _ = &r;
    let mut u = Pair(String::new(), String::new());
    let _b = u.1;
    u = Pair(String::new(), String::new());
    let _ = u.1.len();
    let v = Pair(String::new(), String::new());
    let _c = v.0;
    let _d = v.1;
    let w = (String::new(), 1);
    if true { let _e = w.0; }
    // fine: a destructuring pattern uses only the parts it binds
    let t = (String::new(), String::new(), 1);
    drop(t.1);
    let (_f, _, _) = t;
    let k = (String::new(), String::new());
    drop(k.0);
    match k { (_, ref _g) => {} }
}
