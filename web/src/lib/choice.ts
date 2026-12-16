/**
 * A switch or radio inside a label that holds a title and a hint is named by all of it, which a
 * screen reader reads at every focus. Name the control by its title and describe it by its hint:
 * `<Switch {...choiceNaming(id)} />` with a ChoiceTitle and a ChoiceHint of the same id
 * (components/page.tsx). `owner`, the id of the row's title (`useRowTitle`), goes first in the
 * name, so the same choice in two open rows is told apart.
 */
export function choiceNaming(id: string, hint = true, owner?: string) {
  return {
    "aria-labelledby": owner ? `${owner} ${id}-title` : `${id}-title`,
    "aria-describedby": hint ? `${id}-hint` : undefined,
  }
}
