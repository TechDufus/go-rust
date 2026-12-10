// `None::<&str>` takes its turbofish type; nested `P: IntoIterator<Item = G>,
// G: IntoIterator<Item = Option<N>>` infers N through arrays and Vecs, and
// `vec![None, Some(s)]` / `[None, Some(s)]` type the leading None from later elements.
fn show<N: AsRef<str>>(n: Option<N>) -> String {
    match n {
        Some(s) => s.as_ref().to_string(),
        None => "-".to_string(),
    }
}

fn walk<G, N>(groups: G)
where
    G: IntoIterator<Item = Option<N>>,
    N: AsRef<str>,
{
    let mut it = groups.into_iter().enumerate();
    if let Some((i, first)) = it.next() {
        println!("first {} {}", i, show(first));
    }
    for (i, n) in it {
        println!("{} {}", i, show(n));
    }
}

fn outer<P, G, N>(pattern_groups: P)
where
    P: IntoIterator<Item = G>,
    G: IntoIterator<Item = Option<N>>,
    N: AsRef<str>,
{
    for (pi, groups) in pattern_groups.into_iter().enumerate() {
        println!("pattern {}", pi);
        walk(groups);
    }
}

fn main() {
    walk([None::<&str>, Some("a")]);
    walk(vec![Some(String::from("x")), None]);
    let arr: [Option<&str>; 3] = [Some("p"), None, Some("q")];
    walk(arr);
    outer([[None::<&str>, Some("z")]]);
    outer([[None::<&str>]]);
    outer(vec![vec![None, Some(String::from("w"))]]);
}
