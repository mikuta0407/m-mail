import { Component, type ReactNode } from 'react'
import { Flex, Text, Button } from '@radix-ui/themes'

interface Props {
  children: ReactNode
}

interface State {
  hasError: boolean
  message: string
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { hasError: false, message: '' }

  static getDerivedStateFromError(error: unknown): State {
    return {
      hasError: true,
      message: error instanceof Error ? error.message : String(error),
    }
  }

  handleReset = () => {
    this.setState({ hasError: false, message: '' })
  }

  render() {
    if (this.state.hasError) {
      return (
        <Flex
          direction="column"
          align="center"
          justify="center"
          gap="3"
          style={{ height: '100%', padding: 'var(--space-6)' }}
        >
          <Text size="4" weight="bold" color="red">
            Something went wrong
          </Text>
          <Text size="2" color="gray" style={{ maxWidth: 400, textAlign: 'center' }}>
            {this.state.message}
          </Text>
          <Button variant="soft" onClick={this.handleReset}>
            Try again
          </Button>
        </Flex>
      )
    }
    return this.props.children
  }
}
