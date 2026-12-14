// `Cow<'_, T>::into_owned()` for a user Clone struct T yields T (std's
// blanket `impl<T: Clone> ToOwned for T`), as clap's Error::print does.
use std::borrow::Cow;

#[derive(Clone, Debug, Default)]
struct Styled(String);

struct Err {
    msg: Option<Styled>,
}

impl Err {
    fn formatted(&self) -> Cow<'_, Styled> {
        if let Some(m) = &self.msg {
            Cow::Borrowed(m)
        } else {
            Cow::Owned(Styled("built".to_string()))
        }
    }
}

struct Col {
    content: Styled,
}

impl Col {
    fn new() -> Self {
        Col { content: Styled::default() }
    }
    fn with_content(mut self, content: Styled) -> Self {
        self.content = content;
        self
    }
}

fn main() {
    for e in [Err { msg: Some(Styled("given".into())) }, Err { msg: None }] {
        let style = e.formatted();
        let c = Col::new().with_content(style.into_owned());
        println!("{:?}", c.content);
    }
}
