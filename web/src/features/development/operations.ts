import { graphql } from '../../gql'

export const GitItemFields = graphql(`
  fragment GitItemFields on GitItem {
    id
    kind
    repository
    repositoryUrl
    title
    branch
    sha
    number
    state
    url
    at
    ci { status url }
  }
`)
