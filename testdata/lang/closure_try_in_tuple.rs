// `?` nested inside a tuple / field operand of an inlined closure body returns
// from the closure (regex-syntax Properties::concat); the closure is typed by
// its body, not by the wanted type of the last adapter in the chain.
struct P {
    total: Option<usize>,
    n: u32,
}

struct Props(Box<P>);

fn caps(x: Option<usize>) -> Option<usize> {
    x
}

impl Props {
    fn concat(items: &[Option<usize>]) -> Props {
        let mut props = P { total: Some(0), n: 0 };
        for x in items.iter() {
            props.total = caps(*x)
                .and_then(|len1| Some((len1, props.total?)))
                .and_then(|(a, b)| Some(a.saturating_add(b)));
            props.n += 1;
        }
        Props(Box::new(props))
    }
}

fn first_even(v: &[u32]) -> Option<u32> {
    let f = |i: usize| -> Option<u32> {
        let x = *v.get(i)?;
        if x % 2 == 0 { Some(x) } else { None }
    };
    f(0).or_else(|| f(1))
}

fn main() {
    let p = Props::concat(&[Some(1), Some(2)]);
    println!("{:?} {}", p.0.total, p.0.n);
    let q = Props::concat(&[Some(1), None, Some(4)]);
    println!("{:?} {}", q.0.total, q.0.n);
    println!("{:?} {:?} {:?}", first_even(&[3, 4]), first_even(&[2]), first_even(&[]));
    println!("{:?} {:?}", f2(Some(1), Some(2)), f2(Some(1), None));
    let tot: Option<usize> = Some(5);
    let r = Some(2usize)
        .and_then(|l1| {
            Some((l1, tot?))
        })
        .and_then(|(l1, l2)| Some(l1 * l2));
    println!("{:?}", r);
}

fn f2(x: Option<usize>, t: Option<usize>) -> Option<usize> {
    x.and_then(|len1| Some((len1, t?))).and_then(|(a, b)| Some(a.saturating_add(b)))
}
