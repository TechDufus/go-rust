// `for r in v.iter().filter_map(&func)` with a generic `F: Fn(&T) ->
// Option<U>` (clap's unroll_arg_requires): the loop sees the mapped Some
// payloads; also a closure filter_map and a flat_map in `for`.
#[derive(Debug, Clone, PartialEq)]
enum Pred {
    Present,
    Equals(String),
}

struct Arg {
    id: String,
    requires: Vec<(Pred, String)>,
}

fn unroll<F>(args: &[Arg], func: F, start: &str) -> Vec<String>
where
    F: Fn(&(Pred, String)) -> Option<String>,
{
    let mut out = vec![];
    if let Some(arg) = args.iter().find(|a| a.id == start) {
        for r in arg.requires.iter().filter_map(&func) {
            if let Some(req) = args.iter().find(|a| a.id == r) {
                if !req.requires.is_empty() {
                    out.push(format!("{}+", req.id));
                }
            }
            out.push(r);
        }
    }
    out
}

fn main() {
    let args = vec![
        Arg { id: "a".into(), requires: vec![(Pred::Present, "b".into()), (Pred::Equals("x".into()), "c".into())] },
        Arg { id: "b".into(), requires: vec![(Pred::Present, "c".into())] },
        Arg { id: "c".into(), requires: vec![] },
    ];
    let present = |(p, id): &(Pred, String)| if *p == Pred::Present { Some(id.clone()) } else { None };
    println!("{:?}", unroll(&args, present, "a"));
    println!("{:?}", unroll(&args, |(_, id): &(Pred, String)| Some(id.to_uppercase()), "a"));
    for (p, id) in args.iter().flat_map(|a| a.requires.iter()) {
        println!("req {:?} {}", p, id);
    }
    for n in args.iter().filter_map(|a| if a.requires.is_empty() { None } else { Some(a.requires.len()) }) {
        println!("n {}", n);
    }
}
