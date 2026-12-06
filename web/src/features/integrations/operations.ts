import { graphql } from '../../gql'

export const GitConnectionsQuery = graphql(`
  query GitConnections {
    gitConnections {
      id
      name
      provider
      enabled
      lastEventAt
      repositories {
        id
      }
    }
  }
`)

export const GitConnectionQuery = graphql(`
  query GitConnection($id: ID!) {
    gitConnection(id: $id) {
      id
      name
      provider
      enabled
      webhookUrl
      createdAt
      lastEventAt
      repositories {
        id
        fullName
        url
        lastEventAt
      }
      events(first: 50) {
        id
        receivedAt
        event
        repository
        status
        error
      }
    }
  }
`)

export const CreateGitConnectionMutation = graphql(`
  mutation CreateGitConnection($input: CreateGitConnectionInput!) {
    createGitConnection(input: $input) {
      connection {
        id
        provider
        webhookUrl
      }
      secret
    }
  }
`)

export const UpdateGitConnectionMutation = graphql(`
  mutation UpdateGitConnection($id: ID!, $input: UpdateGitConnectionInput!) {
    updateGitConnection(id: $id, input: $input) {
      id
      name
      enabled
    }
  }
`)

export const RotateGitConnectionSecretMutation = graphql(`
  mutation RotateGitConnectionSecret($id: ID!) {
    rotateGitConnectionSecret(id: $id)
  }
`)

export const DeleteGitConnectionMutation = graphql(`
  mutation DeleteGitConnection($id: ID!) {
    deleteGitConnection(id: $id)
  }
`)

export const ReprocessGitEventMutation = graphql(`
  mutation ReprocessGitEvent($id: ID!) {
    reprocessGitEvent(id: $id) {
      id
      status
    }
  }
`)
